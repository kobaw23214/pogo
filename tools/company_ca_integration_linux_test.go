//go:build linux

package tools

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Run explicitly inside the application image, which has curl, git, Python
// with pip, Node and bubblewrap, in a container started the way Compose
// starts the main service, with a tmpfs at /run/pogo-ca:
// POGO_COMPANY_CA_IMAGE_TEST=1. A host test cannot establish the image's
// clients or its namespaces.
func TestCompanyCAThroughSandboxedBash(t *testing.T) {
	if os.Getenv("POGO_COMPANY_CA_IMAGE_TEST") != "1" {
		t.Skip("requires the application image with a tmpfs at /run/pogo-ca")
	}
	if info, err := os.Stat(DefaultCompanyCABundleDir); err != nil || !info.IsDir() {
		t.Fatalf("start the container with --tmpfs %s, as the offline bundle's Compose does", DefaultCompanyCABundleDir)
	}
	companyCAEnvironment(t)
	t.Setenv(EnvSandbox, SandboxEnforce)
	t.Setenv(EnvSandboxNet, "1")

	// Without a certificate in the directory nothing changes.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "README.txt"), []byte("put the company CA here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvCompanyCADir, empty)
	before := os.Environ()
	if c, err := SetupCompanyCA(); c != nil || err != nil {
		t.Fatalf("no certificate: %+v %v", c, err)
	}
	if !slices.Equal(os.Environ(), before) {
		t.Fatal("the environment changed without a company certificate")
	}

	// A site, and a git repository on it, with a certificate the company's CA signed.
	authority, certificate, key := testCompanyCA(t)
	repository := filepath.Join(t.TempDir(), "repo.git")
	work := t.TempDir()
	git := func(dir string, args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Pogo", "-c", "user.email=pogo@example.invalid", "-c", "init.defaultBranch=main"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+work)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(work, "init", "--bare", repository)
	git(work, "init", "site")
	if err := os.WriteFile(filepath.Join(work, "site", "README"), []byte("company repository\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(filepath.Join(work, "site"), "add", "README")
	git(filepath.Join(work, "site"), "commit", "-m", "first")
	git(filepath.Join(work, "site"), "push", repository, "main")
	git(repository, "update-server-info")
	pair, err := tls.X509KeyPair(certificate, key)
	if err != nil {
		t.Fatal(err)
	}
	site := http.NewServeMux()
	site.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "company-site-ok") })
	site.HandleFunc("/simple/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	site.Handle("/repo.git/", http.StripPrefix("/repo.git/", http.FileServer(http.Dir(repository))))
	server := httptest.NewUnstartedServer(site)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	server.StartTLS()
	defer server.Close()
	url := "https://localhost:" + server.URL[strings.LastIndexByte(server.URL, ':')+1:]

	// Not trusted before: the system's certificates do not know the company.
	if out, err := exec.Command("curl", "--noproxy", "*", "-fsS", "--max-time", "5", url+"/").CombinedOutput(); err == nil {
		t.Fatalf("the site was trusted before the company's CA was set up: %s", out)
	}

	ca := t.TempDir()
	if err := os.WriteFile(filepath.Join(ca, "company-ca.pem"), authority, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvCompanyCADir, ca)
	c, err := SetupCompanyCA()
	if err != nil || c == nil || c.Certificates != 1 || len(c.Set) != len(CompanyCAVariables) {
		t.Fatalf("setup: %+v %v", c, err)
	}

	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	// Each on its own line, so one that fails names itself and the others still run.
	command := "" +
		"curl --noproxy '*' -fsS --max-time 10 " + quote(url+"/") + " && echo ' curl' || echo 'curl failed'\n" +
		"python3 -c 'import sys; from pip._vendor import requests; print(requests.get(sys.argv[1], timeout=10).text, \"requests\")' " + quote(url+"/") + " || echo 'requests failed'\n" +
		"git ls-remote " + quote(url+"/repo.git") + " | grep -q refs/heads/main && echo 'git-ok git' || echo 'git failed'\n" +
		"node -e 'fetch(process.argv[1]).then(r => r.text()).then(t => console.log(t + \" node\"))' " + quote(url+"/") + " || echo 'node failed'\n" +
		// pip reads PIP_CERT: an index it trusts says the package is not there, rather than a certificate error.
		"python3 -m pip download --disable-pip-version-check --no-deps --no-cache-dir -d \"$TMPDIR/pip\" --index-url " + quote(url+"/simple/") + " pogo-company-ca-probe >\"$TMPDIR/pip.log\" 2>&1\n" +
		"if grep -q 'No matching distribution' \"$TMPDIR/pip.log\" && ! grep -qiE 'certificate|ssl' \"$TMPDIR/pip.log\"; then echo 'pip-ok pip'; else cat \"$TMPDIR/pip.log\"; fi\n"
	for _, run := range []struct {
		name string
		bash *Bash
	}{
		{"shared sandbox", &Bash{Cwd: t.TempDir()}},
		{"per-session sandbox", func() *Bash { ws := t.TempDir(); return &Bash{Cwd: ws, Scope: &CommandScope{Cwd: ws, Network: true}} }()},
	} {
		args, err := json.Marshal(map[string]any{"command": command, "timeout": 120})
		if err != nil {
			t.Fatal(err)
		}
		result, err := run.bash.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("%s: %v", run.name, err)
		}
		for _, want := range []string{"company-site-ok curl", "company-site-ok requests", "git-ok git", "company-site-ok node", "pip-ok pip"} {
			if !strings.Contains(result.Text, want) {
				t.Errorf("%s: missing %q in:\n%s", run.name, want, result.Text)
			}
		}
	}
}
