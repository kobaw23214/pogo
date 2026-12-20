package tools

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// The company's own certificate authority, for the commands the agent runs.
//
// The offline bundle mounts the installer's init/ca read-only at /etc/pogo-ca,
// and Pogo itself reads it there through SSL_CERT_DIR, set in Compose. The
// programs a command runs do not all look there. OpenSSL wants one file, or a
// directory of hashed names; requests and pip carry certifi's bundle and read
// no system store; git over https reads its own variable; Node only adds to
// the list it was built with. So when the directory holds certificates, Pogo
// writes the system's bundle followed by them, and theirs alone, into a
// directory of its own, points five variables at them for every command it
// starts, and shows that directory to both sandboxes. With no certificate
// there nothing at all changes.
const (
	// EnvCompanyCADir names the directory of the company's certificates
	// (PEM). Default DefaultCompanyCADir.
	EnvCompanyCADir     = "POGO_COMPANY_CA_DIR"
	DefaultCompanyCADir = "/etc/pogo-ca"
	// EnvCompanyCABundleDir names where the two files are written: a small
	// tmpfs of the main service in the offline bundle. It has to exist and
	// be writable; it is not under /tmp, which the per-session sandbox
	// replaces with a /tmp of its own. Default DefaultCompanyCABundleDir.
	EnvCompanyCABundleDir     = "POGO_COMPANY_CA_BUNDLE_DIR"
	DefaultCompanyCABundleDir = "/run/pogo-ca"

	companyCABundleFile  = "ca-bundle.pem"
	companyCAOnlyFile    = "company.pem"
	maxCompanyCAFile     = 1 << 20
	maxCompanyCACerts    = 64
	companyCAWriteSuffix = ".pogo-new"
)

// CompanyCAVariables are the variables a command is given, in this order:
// OpenSSL's programs (curl, Python's ssl), requests, pip, git, and Node, which
// takes only the company's.
var CompanyCAVariables = []string{"SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "PIP_CERT", "GIT_SSL_CAINFO", "NODE_EXTRA_CA_CERTS"}

// systemCABundles are where distributions keep the system's bundle, in the
// order crypto/x509 looks for them on Linux.
var systemCABundles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/tls/cacert.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

// CompanyCA is what SetupCompanyCA did.
type CompanyCA struct {
	Certificates int      // the company's, after duplicates
	Bundle       string   // the system's bundle, then the company's
	Company      string   // the company's alone
	Set          []string // the variables it set; one the operator set stays theirs
	Skipped      []string // "file: reason"
}

// companyCertificates reads every regular file in dir the way crypto/x509
// reads SSL_CERT_DIR: its PEM certificate blocks, nothing else. A private key
// beside them is never parsed or copied. In file-name order, each certificate
// once.
func companyCertificates(dir string) (certs [][]byte, skipped []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	seen := map[[32]byte]bool{}
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > maxCompanyCAFile {
			skipped = append(skipped, name+": larger than 1 MiB")
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			skipped = append(skipped, name+": not readable")
			continue
		}
		for rest := data; ; {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
				continue
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				skipped = append(skipped, name+": not a valid certificate")
				continue
			}
			sum := sha256.Sum256(block.Bytes)
			if seen[sum] {
				continue
			}
			if len(certs) == maxCompanyCACerts {
				skipped = append(skipped, fmt.Sprintf("%s: more than %d certificates", name, maxCompanyCACerts))
				continue
			}
			seen[sum] = true
			certs = append(certs, block.Bytes)
		}
	}
	return certs, skipped, nil
}

// writeCompanyCA writes the two files under out; nil when dir holds no
// certificate, and then nothing is written.
func writeCompanyCA(dir, out string, systemBundles []string) (*CompanyCA, error) {
	certs, skipped, err := companyCertificates(dir)
	if err != nil {
		return nil, fmt.Errorf("company CA: cannot read %s: %w", dir, err)
	}
	if len(certs) == 0 {
		return nil, nil
	}
	var system []byte
	for _, candidate := range systemBundles {
		if system, err = os.ReadFile(candidate); err == nil && len(bytes.TrimSpace(system)) > 0 {
			break
		}
		system = nil
	}
	if system == nil {
		return nil, errors.New("company CA: the system's certificate bundle was not found, so commands keep the system's own")
	}
	var company bytes.Buffer
	for _, der := range certs {
		_ = pem.Encode(&company, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	bundle := append(append([]byte{}, bytes.TrimRight(system, "\n")...), '\n')
	bundle = append(bundle, company.Bytes()...)
	info, err := os.Stat(out)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("company CA: %s is not a directory here, so commands keep the system's certificates", out)
	}
	c := &CompanyCA{Certificates: len(certs), Bundle: filepath.Join(out, companyCABundleFile), Company: filepath.Join(out, companyCAOnlyFile), Skipped: skipped}
	for path, data := range map[string][]byte{c.Bundle: bundle, c.Company: company.Bytes()} {
		// Readable by every command, whichever user it runs as; replaced whole,
		// so a command starting meanwhile reads the old file or the new one.
		temporary := path + companyCAWriteSuffix
		if err := os.WriteFile(temporary, data, 0o644); err != nil {
			return nil, fmt.Errorf("company CA: cannot write in %s: %w", out, err)
		}
		if err := os.Chmod(temporary, 0o644); err != nil {
			return nil, fmt.Errorf("company CA: %w", err)
		}
		if err := os.Rename(temporary, path); err != nil {
			return nil, fmt.Errorf("company CA: %w", err)
		}
	}
	return c, nil
}

// SetupCompanyCA, when the company's directory holds certificates, writes the
// two files and gives every command this process starts afterwards the five
// variables. It runs before anything reads the sandbox's environment: the
// variables are added to the names both sandboxes pass on (EnvSandboxEnvPass)
// and the directory to what the per-session one shows read-only
// (EnvSandboxSystemDirs); the shared one shows the whole filesystem. Child
// processes inherit all of it, subagents included. This process's own
// certificates are loaded before anything changes, so Pogo keeps reading
// SSL_CERT_DIR exactly as Compose says. nil when there is nothing to do.
func SetupCompanyCA() (*CompanyCA, error) {
	dir := strings.TrimSpace(os.Getenv(EnvCompanyCADir))
	if dir == "" {
		dir = DefaultCompanyCADir
	}
	out := strings.TrimSpace(os.Getenv(EnvCompanyCABundleDir))
	if out == "" {
		out = DefaultCompanyCABundleDir
	}
	return setupCompanyCA(dir, out, systemCABundles)
}

func setupCompanyCA(dir, out string, systemBundles []string) (*CompanyCA, error) {
	c, err := writeCompanyCA(dir, out, systemBundles)
	if c == nil || err != nil {
		return nil, err
	}
	// Loaded once per process: from here on SSL_CERT_FILE is the commands'.
	_, _ = x509.SystemCertPool()
	values := map[string]string{"SSL_CERT_FILE": c.Bundle, "REQUESTS_CA_BUNDLE": c.Bundle, "PIP_CERT": c.Bundle, "GIT_SSL_CAINFO": c.Bundle, "NODE_EXTRA_CA_CERTS": c.Company}
	for _, name := range CompanyCAVariables {
		if _, set := os.LookupEnv(name); set {
			continue
		}
		if err := os.Setenv(name, values[name]); err != nil {
			return nil, err
		}
		c.Set = append(c.Set, name)
	}
	if err := os.Setenv(EnvSandboxEnvPass, joinOnce(os.Getenv(EnvSandboxEnvPass), ",", CompanyCAVariables)); err != nil {
		return nil, err
	}
	if err := os.Setenv(EnvSandboxSystemDirs, joinOnce(os.Getenv(EnvSandboxSystemDirs), string(os.PathListSeparator), []string{filepath.Clean(out)})); err != nil {
		return nil, err
	}
	return c, nil
}

// joinOnce appends to a separated list what it does not hold yet.
func joinOnce(list, separator string, add []string) string {
	var out []string
	seen := map[string]bool{}
	for _, item := range append(strings.Split(list, separator), add...) {
		if item = strings.TrimSpace(item); item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	return strings.Join(out, separator)
}
