package web

import (
	"archive/zip"
	"bytes"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComputerDownloadWindowsPackage(t *testing.T) {
	const (
		route = "/api/computers/client/windows-amd64"
		name  = "PogoDive-0.3.2-win-x64.zip"
	)
	var pkg bytes.Buffer
	w := zip.NewWriter(&pkg)
	f, err := w.Create("Install.ps1")
	checkComputer(t, err)
	_, err = io.WriteString(f, "# fixture")
	checkComputer(t, err)
	checkComputer(t, w.Close())
	path := filepath.Join(t.TempDir(), name)
	checkComputer(t, os.WriteFile(path, pkg.Bytes(), 0600))
	t.Setenv("POGO_COMPUTER_WINDOWS_PACKAGE", path)
	if got, product := windowsClientPackage(); got != "0.3.2" || product != "PogoDive" {
		t.Fatalf("version = %q", got)
	}

	disabled, _ := newStudioHarness(t, nil)
	computerRead(t, disabled.do("GET", route, ""), 404, nil)
	d := newComputerLab(t)
	h, _ := newStudioHarness(t, nil, d.enable)
	checkCatalog := func(version string) {
		t.Helper()
		var got struct {
			Version  string `json:"client_version"`
			Download bool   `json:"windows_download"`
		}
		computerRead(t, h.do("GET", "/api/computers", ""), 200, &got)
		if got.Version != version || got.Download != (version != "") {
			t.Fatalf("unexpected catalog availability: %+v", got)
		}
	}
	checkCatalog("0.3.2")
	computerRead(t, h.get(route), 401, nil)
	computerRead(t, h.do("GET", route+"?token="+h.token, ""), 404, nil)
	req, err := http.NewRequestWithContext(d.ctx, "GET", h.srv.URL+route, nil)
	checkComputer(t, err)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := h.srv.Client().Do(req)
	checkComputer(t, err)
	computerRead(t, res, 404, nil)
	r := h.do("GET", route+"?path=ignored&filename=ignored", "")
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	checkComputer(t, err)
	if r.StatusCode != http.StatusOK || !bytes.Equal(body, pkg.Bytes()) {
		t.Fatalf("download status = %d, body bytes = %d", r.StatusCode, len(body))
	}
	disposition, params, err := mime.ParseMediaType(r.Header.Get("Content-Disposition"))
	checkComputer(t, err)
	if disposition != "attachment" || params["filename"] != name ||
		r.Header.Get("Content-Type") != "application/zip" ||
		r.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(r.Header.Get("Cache-Control"), "no-store") {
		t.Fatal("package metadata missing or unsafe")
	}
	checkComputer(t, os.Remove(path))
	checkCatalog("")
	computerRead(t, h.do("GET", route, ""), 404, nil)
}

func TestComputerDownloadInvalidPackage(t *testing.T) {
	const name = "PogoConnect-1.23.456-win-x64.zip"
	checkBlocked := func(path string) {
		t.Helper()
		t.Setenv("POGO_COMPUTER_WINDOWS_PACKAGE", path)
		if version, product := windowsClientPackage(); version != "" || product != "" {
			t.Fatal("invalid package advertised")
		}
	}
	checkBlocked("")
	checkBlocked(name)
	dir := t.TempDir()
	for _, n := range []string{
		"PogoConnect-win-x64.zip", "PogoConnect-1.0-win-x64.zip",
		"PogoConnect-1.2.3a-win-x64.zip", "PogoConnect-1.2.3-win-arm64.zip",
		"PogoConnect-1.2.3-win-x64.zip.exe", "other-1.2.3-win-x64.zip",
	} {
		path := filepath.Join(dir, n)
		checkComputer(t, os.WriteFile(path, []byte("PK\x03\x04mock"), 0600))
		checkBlocked(path)
	}
	path := filepath.Join(dir, name)
	checkComputer(t, os.Mkdir(path, 0700))
	checkBlocked(path)
	checkComputer(t, os.Remove(path))
	checkComputer(t, os.WriteFile(path, nil, 0600))
	checkBlocked(path)
	checkComputer(t, os.WriteFile(path, []byte("<html>error</html>"), 0600))
	checkBlocked(path)
	checkComputer(t, os.WriteFile(path, []byte("PK\x03\x04mock"), 0600))
	checkComputer(t, os.Truncate(path, windowsPackageLimit+1))
	checkBlocked(path)
	checkComputer(t, os.Truncate(path, 8))
	link := filepath.Join(t.TempDir(), name)
	if err := os.Symlink(path, link); err == nil {
		checkBlocked(link)
	}
}

func TestComputerDownloadPackageNames(t *testing.T) {
	for _, prefix := range []string{"PogoConnect", "PogoDive", "AwesomeDive"} {
		path := filepath.Join(t.TempDir(), prefix+"-0.8.2-win-x64.zip")
		checkComputer(t, os.WriteFile(path, []byte("PK\x03\x04"), 0600))
		t.Setenv("POGO_COMPUTER_WINDOWS_PACKAGE", path)
		if got, product := windowsClientPackage(); got != "0.8.2" || product != prefix {
			t.Fatalf("package %s: got %q", prefix, got)
		}
	}
}
