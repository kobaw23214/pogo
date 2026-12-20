package web

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const windowsPackageLimit = 512 << 20

var windowsPackageName = regexp.MustCompile(`^(?:PogoConnect|PogoDive|AwesomeDive)-([0-9]+\.[0-9]+\.[0-9]+)-win-x64\.zip$`)

// The deployment supplies a single read-only release artifact. The request
// has no say in the filesystem path, filename or release version.
func openWindowsClient() (*os.File, os.FileInfo, string) {
	path := os.Getenv("POGO_COMPUTER_WINDOWS_PACKAGE")
	match := windowsPackageName.FindStringSubmatch(filepath.Base(path))
	if !filepath.IsAbs(path) || match == nil {
		return nil, nil, ""
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 4 || before.Size() > windowsPackageLimit {
		return nil, nil, ""
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, ""
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || before.Size() != info.Size() {
		file.Close()
		return nil, nil, ""
	}
	// Avoid advertising an unpopulated mount or an HTML error page as the
	// ZIP. The published digest is still the integrity check for installation.
	var magic [4]byte
	if _, err := file.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "PK\x03\x04" {
		file.Close()
		return nil, nil, ""
	}
	return file, info, match[1]
}

func windowsClientPackage() (version, product string) {
	file, info, version := openWindowsClient()
	if file == nil {
		return "", ""
	}
	file.Close()
	product, _, _ = strings.Cut(info.Name(), "-")
	return version, product
}

func (s *Server) computerDownload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.computerOwner(w, r); !ok {
		return
	}
	file, info, _ := openWindowsClient()
	if file == nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", attachmentDisposition(info.Name()))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, info.Name(), info.ModTime(), io.NewSectionReader(file, 0, info.Size()))
}
