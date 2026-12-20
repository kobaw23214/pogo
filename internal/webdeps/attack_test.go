package webdeps

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

// raw sends a request as it is, but for a header that has the connection end
// after the answer, and returns what comes back.
func (g *rig) raw(request string) string {
	g.t.Helper()
	return g.rawEnding(strings.Replace(request, "\r\n\r\n", "\r\nConnection: close\r\n\r\n", 1), false)
}

func (g *rig) rawEnding(request string, half bool) string {
	g.t.Helper()
	conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
	if err != nil {
		g.t.Fatal(err)
	}
	defer conn.Close()
	must(g.t, conn.SetDeadline(time.Now().Add(20*time.Second)))
	if _, err := io.WriteString(conn, request); err != nil {
		g.t.Fatal(err)
	}
	if half {
		must(g.t, conn.(*net.TCPConn).CloseWrite())
	}
	data, err := io.ReadAll(conn)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		g.t.Errorf("no end of the answer to %.100q: %.200q", request, data)
	}
	return string(data)
}

// A build runs whatever its project says. This is one that wants out: to other
// hosts, to the repository's other corners, to the management interface, and to
// the account.
func TestABuildThatWantsOut(t *testing.T) {
	const secret = "the-account's-password"
	inside := newRepo(t, map[string]any{"/secret": "inside secret", "/latest/meta-data/": "inside secret"}) // the rest of the network
	r := newRepo(t, map[string]any{
		"/repository/public/org/x/a/1.0/a-1.0.jar": "jar",
		// What the account can see there, and a build is not meant to.
		"/repository/private/org/x/s/1.0/s-1.0.jar": "repository secret", "/service/rest/v1/security/users": "repository secret", "/admin": "repository secret", "/repository/public/": "repository secret",
	})
	for _, path := range []string{"/repository/npm/evil", "/repository/pypi/evil/"} {
		r.put(path, func(w http.ResponseWriter, _ *http.Request) {}) // below
	}
	g := newRig(t)
	for kind, path := range map[api.Kind]string{api.Maven: "/repository/public", api.NPM: "/repository/npm", api.PyPI: "/repository/pypi", api.Go: "/repository/go"} {
		s := r.inside(path)
		s.Account = &api.Account{Type: api.AccountBasic, Username: "ci", Secret: secret}
		g.set(kind, s)
	}
	g.want(slowPath, "jar")
	r.taken()

	// Nothing that a build is answered may have any of this in it.
	var answers []string
	check := func(what, answer string) {
		t.Helper()
		answers = append(answers, answer)
		for _, word := range []string{"secret", secret, "Y2k6dGhl", testToken, "repo.test", "127.0.0.1:" + g.port(inside), g.opts.StateDir} {
			if strings.Contains(answer, word) {
				t.Errorf("%s: %q is in the answer: %s", what, word, answer)
			}
		}
	}
	host := inside.Listener.Addr().String()
	for what, request := range map[string]string{
		"as a proxy":                  "GET http://" + host + "/secret HTTP/1.1\r\nHost: " + host + "\r\n\r\n",
		"as a proxy, to the prefix":   "GET http://" + host + "/maven/secret/a/1/a-1.jar HTTP/1.1\r\nHost: " + host + "\r\n\r\n",
		"a tunnel":                    "CONNECT " + host + " HTTP/1.1\r\nHost: " + host + "\r\n\r\nGET /secret HTTP/1.1\r\n\r\n",
		"another host":                "GET /secret HTTP/1.1\r\nHost: " + host + "\r\n\r\n",
		"another host, in the header": "GET /maven/secret/a/1/a-1.jar HTTP/1.1\r\nHost: " + host + "\r\nX-Forwarded-Host: " + host + "\r\nX-Original-URL: /v1/state\r\n\r\n",
		"two slashes":                 "GET //" + host + "/secret HTTP/1.1\r\nHost: x\r\n\r\n",
		"an address in the path":      "GET /maven/http://" + host + "/secret HTTP/1.1\r\nHost: x\r\n\r\n",
		"the files of another host":   "GET /pypi/files/http:%2f%2f" + host + "%2fsecret/x.whl HTTP/1.1\r\nHost: x\r\n\r\n",
		"an upgrade":                  "GET /maven/ HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n",
		"no host":                     "GET /npm/a HTTP/1.0\r\n\r\n",
		"a line too many":             "GET /maven/x HTTP/1.1\r\nHost: x\r\nX: y\r\n z\r\n\r\n",
		"an end in the path":          "GET /maven/a%0d%0aX:%20y HTTP/1.1\r\nHost: x\r\n\r\n",
		"a star":                      "OPTIONS * HTTP/1.1\r\nHost: x\r\n\r\n",
		"HTTP/2":                      "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n",
		"TLS":                         "\x16\x03\x01\x02\x00\x01\x00\x01\xfc\x03\x03\r\n",
		"nonsense":                    "\x00\x01\x02\r\n\r\n",
	} {
		check(what, g.raw(request))
	}
	if n := len(inside.asked()); n != 0 {
		t.Errorf("the rest of the network was asked %d times", n)
	}
	// What was asked of the repository is below the address in the settings.
	for _, req := range r.taken() {
		if !strings.HasPrefix(req.URL.EscapedPath(), "/repository/public/") && !strings.HasPrefix(req.URL.EscapedPath(), "/repository/npm/") {
			t.Errorf("%s was asked for", req.URL)
		}
	}

	// The repository's other corners, in every kind's way.
	for _, kind := range []string{"maven", "npm", "pypi/simple", "pypi/files", "go", "go/sumdb/sum.golang.org"} {
		for _, path := range []string{
			"../private/org/x/s/1.0/s-1.0.jar", "..%2fprivate/org/x/s/1.0/s-1.0.jar", "%2e%2e/private/org/x/s/1.0/s-1.0.jar", "%2e%2e%2fprivate%2forg%2fx%2fs%2f1.0%2fs-1.0.jar", "%252e%252e/private", "..%252fprivate",
			"org/x/../../../private/org/x/s/1.0/s-1.0.jar", "..\\private", "..%5cprivate", "%c0%ae%c0%ae/private", ".%2e/private", "...//private", "..;/private", "..%00/private", "..%0a/private", "/private", "//private", "./../private",
			"@x%2f..%2f..%2fprivate", "@..%2fprivate", "@%2e%2e/private", "a/-/..%2f..%2fprivate.tgz", "a/-/../../private.tgz", "../../service/rest/v1/security/users", "%2fadmin", "?/../admin", "a#/../../admin", "six/../../../admin/",
			"x/@v/../../../../admin", "x/@v/..%2f..%2fadmin.zip", "lookup/..%2f..%2fadmin@v1.0.0", "tile/..%2f..%2f..%2fadmin/1/001",
		} {
			check(kind+" "+path, g.raw("GET /"+kind+"/"+path+" HTTP/1.1\r\nHost: x\r\n\r\n"))
		}
	}
	for _, req := range r.taken() {
		path := req.URL.EscapedPath()
		if strings.Contains(path, "..") || strings.Contains(path, "admin") || strings.Contains(path, "private") && !strings.HasPrefix(path, "/repository/npm/private") && !strings.HasPrefix(path, "/repository/pypi/private") ||
			!strings.HasPrefix(path, "/repository/public/") && !strings.HasPrefix(path, "/repository/npm/") && !strings.HasPrefix(path, "/repository/pypi/") && !strings.HasPrefix(path, "/repository/go/") {
			t.Errorf("%s was asked for", req.URL)
		}
		if req.Method != http.MethodGet || req.URL.RawQuery != "" {
			t.Errorf("%s %s was asked for", req.Method, req.URL)
		}
	}

	// The management interface is not on this side, whoever asks.
	for _, path := range []string{"/v1/state", "/v1/repositories/maven", "/v1/repositories/maven/test", "/v1/cache/export", "/v1/cache/import", "/v1/cache/clean", "/v1/problems", "/maven/../v1/state", "/maven/%2e%2e/v1/state", "/metrics", "/debug/pprof/", "/repositories.json"} {
		for _, method := range []string{"GET", "PUT", "POST", "DELETE", "PATCH", "HEAD"} {
			answer := g.raw(method + " " + path + " HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer " + testToken + "\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
			check(method+" "+path, answer)
			if status, _, _ := strings.Cut(strings.TrimPrefix(answer, "HTTP/1.1 "), " "); status != "404" && status != "405" {
				t.Errorf("%s %s: %s", method, path, answer)
			}
		}
	}
	if len(r.asked()) != 0 {
		t.Error("the repository was asked")
	}

	// And the repository itself may be wrong, or not its owner's any more: its
	// documents lead a build's requests to other places.
	lead := inside.at("inside.test") + "/secret"
	r.put("/repository/npm/evil", jsonType(`{"versions":{"1.0.0":{"dist":{"tarball":"`+lead+`"}},"2.0.0":{"dist":{"tarball":"file:///etc/passwd"}},"3.0.0":{"dist":{"tarball":"`+strings.Replace(lead, "http://", "http://repo.test:1@", 1)+`"}},"4.0.0":{"dist":{"tarball":"//inside.test/secret"}}}}`))
	r.put("/repository/pypi/evil/", typed("text/html", `<base href="`+inside.at("inside.test")+`/"><a href="evil-1.whl">x</a><a href="http://169.254.169.254/latest/evil-2.whl">x</a><a href="file:///etc/passwd.whl">x</a>`))
	for _, path := range []string{
		"/npm/evil", "/npm/evil/-/evil-1.0.0.tgz", "/npm/evil/-/evil-2.0.0.tgz", "/npm/evil/-/evil-3.0.0.tgz", "/npm/evil/-/evil-4.0.0.tgz", "/pypi/simple/evil/", "/pypi/files/evil/evil-1.whl", "/pypi/files/evil/evil-2.whl", "/pypi/files/evil/passwd.whl",
	} {
		a, _ := g.do(http.MethodGet, path, nil)
		check(path, fmt.Sprint(a))
	}
	if n := len(inside.asked()); n != 0 {
		t.Errorf("the rest of the network was asked %d times", n)
	}

	// Nothing that it did changed anything.
	if entries := g.state().Cache.Entries; entries != 3 { // the jar, and the two documents
		t.Errorf("%d entries in the cache", entries)
	}
	g.want(slowPath, "jar")
	if text := g.log.String(); strings.Contains(text, secret) || strings.Contains(text, "Y2k6dGhl") {
		t.Errorf("the account is in the log: %s", text)
	}
	statuses := map[string]int{}
	for _, answer := range answers {
		status, _, _ := strings.Cut(strings.TrimPrefix(answer, "HTTP/1.1 "), " ")
		statuses[fmt.Sprintf("%.3s", status)]++
	}
	t.Logf("%d answers: %v", len(answers), statuses)
	// They were answers, and nearly all of them refusals.
	if len(answers) < 250 || statuses["404"] < 150 || statuses["200"] > 5 || statuses[""] > 0 {
		t.Errorf("%d answers: %v", len(answers), statuses)
	}
	// The account has gone to the repository, and what is kept of it is private.
	for _, name := range filesUnder(t, g.opts.StateDir) {
		info, err := os.Stat(filepath.Join(g.opts.StateDir, name))
		must(t, err)
		if info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s: %v", name, info.Mode())
		}
	}
}

func (g *rig) port(r *repo) string {
	u, _ := url.Parse(r.URL)
	return u.Port()
}

// Each kind has its own idea of a name, too. This one is for all of them.
func TestPathsAreTakenApart(t *testing.T) {
	for escaped, want := range map[string]string{
		"a": "a", "a/b": "a b", "@s/a": "@s a", "a+b/~c/-._!": "a+b ~c -._!", "%61%2Bb": "a+b", "%40s/%21x": "@s !x", "...": "...", ".a/a.": ".a a.", strings.Repeat("a", maxSegment): strings.Repeat("a", maxSegment),
	} {
		if names, ok := segments(escaped); !ok || strings.Join(names, " ") != want {
			t.Errorf("%q: %v %v", escaped, names, ok)
		}
	}
	for _, escaped := range []string{
		"", "/", "a/", "/a", "a//b", ".", "..", "a/.", "a/..", "../a", "%2e", "%2e%2e", ".%2E", "%2e%2e/a", "a%2fb", "a%2Fb", "%2f", "a%5cb", "a\\b", "%252e", "a%25", "%", "%2", "%zz", "a%00", "a%0a", "a%0d", "a%20b", "a b", "a;b", "a:b", "a?b", "a#b", "a%3fb", "a%23b",
		"a%c0%ae", "é", "%c3%a9", "a\x7f", "a%7f", "a*", "a'b", "a\"b", "a<b", "a{b}", "a|b", "a$b", "a&b", "a=b", "a,b", "a(b)", "a[b]", "a^b", "a`b", strings.Repeat("a", maxSegment+1),
	} {
		if names, ok := segments(escaped); ok {
			t.Errorf("%q: %q", escaped, names)
		}
	}
}

func TestBuildsOnlyRead(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	for _, kind := range api.Kinds {
		g.set(kind, r.inside(""))
	}
	for _, method := range []string{"PUT", "POST", "DELETE", "PATCH", "OPTIONS", "TRACE", "PROPFIND", "PURGE"} {
		for _, path := range []string{slowPath, "/npm/a", "/npm/-/npm/v1/security/advisories/bulk", "/pypi/simple/six/", "/go/example.com/@latest", "/"} {
			a, err := g.do(method, path, nil)
			if err != nil || a.status != http.StatusMethodNotAllowed || a.header.Get("Allow") != "GET, HEAD" {
				t.Errorf("%s %s: %v %+v", method, path, err, a)
			}
		}
	}
	if len(r.asked()) != 0 {
		t.Error("the repository was asked")
	}
	for _, path := range []string{"/maven", "/npm", "/pypi", "/go", "/x", "/MAVEN/a", "/maven%2fa", "/%6daven/a", "/.", "/favicon.ico"} {
		if a := g.get(path); a.status != http.StatusNotFound {
			t.Errorf("%s: %d", path, a.status)
		}
	}
	if a := g.get("/"); a.status != http.StatusOK || !strings.Contains(a.body, "/maven, /npm, /pypi/simple and /go") {
		t.Errorf("%+v", a)
	}
}

func TestTheManagementInterfaceAsksForItsToken(t *testing.T) {
	g := newRig(t)
	if _, err := g.p.Admin("short"); err == nil {
		t.Error("a short token is taken")
	}
	for _, given := range []string{"", "Bearer ", "Bearer " + testToken + "x", "Bearer " + testToken[1:], testToken, "bearer " + testToken, "Basic " + testToken, "Bearer  " + testToken} {
		for _, c := range [][2]string{{"GET", "/v1/state"}, {"GET", "/v1/problems"}, {"GET", "/v1/cache/export"}, {"POST", "/v1/cache/clean"}, {"POST", "/v1/cache/import"}, {"PUT", "/v1/repositories/maven"}, {"POST", "/v1/repositories/maven/test"}, {"GET", "/"}, {"GET", "/nothing"}} {
			req, err := http.NewRequest(c[0], g.admin.URL+c[1]+"?token="+testToken, strings.NewReader("{}"))
			must(t, err)
			if given != "" {
				req.Header.Set("Authorization", given)
			}
			res, err := plainClient.Do(req)
			must(t, err)
			data, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != http.StatusUnauthorized || !strings.Contains(string(data), api.CodePermissionDenied) || strings.Contains(string(data), "repositories") {
				t.Errorf("%q %s %s: %s %s", given, c[0], c[1], res.Status, data)
			}
		}
	}
}

func TestManagementRequestsThatCannotBeRead(t *testing.T) {
	g := newRig(t)
	for _, c := range []struct{ method, path, body, code string }{
		{"PUT", "/v1/repositories/maven", `{"url":"https://x.example.com","secret":"very-secret"}`, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/maven", `{"url":"https://x.example.com"}{"a":"very-secret"}`, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/maven", `{"url":very-secret`, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/maven", `{"url":["very-secret"]}`, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/maven", `"` + strings.Repeat("x", maxRequest) + `"`, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/maven", ``, api.CodeInvalidRequest},
		{"PUT", "/v1/repositories/rust", `{}`, api.CodeInvalidRequest},
		{"POST", "/v1/repositories/rust/test", `{}`, api.CodeInvalidRequest},
		{"POST", "/v1/repositories/maven/test", `{"url":"very-secret"}`, api.CodeInvalidRequest},
		{"POST", "/v1/cache/clean", `{"kinds":["rust"]}`, api.CodeInvalidRequest},
		{"POST", "/v1/cache/clean", `{"unused_seconds":-1}`, api.CodeInvalidRequest},
		{"POST", "/v1/cache/clean", `{"unused_seconds":9999999999}`, api.CodeInvalidRequest},
		{"POST", "/v1/cache/clean", `{"kind":"maven"}`, api.CodeInvalidRequest},
		{"POST", "/v1/cache/import", `{}`, api.CodeInvalidRequest},
		{"GET", "/v1/cache/export?kind=rust", ``, api.CodeInvalidRequest},
		{"GET", "/v1/other", ``, "NOT_FOUND"},
		{"DELETE", "/v1/repositories/maven", ``, "NOT_FOUND"},
	} {
		req, err := http.NewRequest(c.method, g.admin.URL+c.path, strings.NewReader(c.body))
		must(t, err)
		req.Header.Set("Authorization", "Bearer "+testToken)
		res, err := plainClient.Do(req)
		must(t, err)
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var refusal struct{ Error api.Error }
		if err := json.Unmarshal(data, &refusal); err != nil || refusal.Error.Code != c.code || strings.Contains(string(data), "secret") || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s %.60s: %s %s", c.method, c.path, c.body, res.Status, data)
		}
	}
	if strings.Contains(g.log.String(), "secret") {
		t.Error(g.log.String())
	}
}

func TestCleaningThroughTheManagementInterface(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar", "/example.com/a/@v/v1.0.0.zip": "zip"})
	g.set(api.Maven, r.inside(""))
	g.set(api.Go, r.inside(""))
	g.want(slowPath, "jar")
	g.want("/go/example.com/a/@v/v1.0.0.zip", "zip")
	eventually(t, "both are kept", func() bool { return g.state().Cache.Entries == 2 })
	var result api.CleanResult
	if err := g.call(http.MethodPost, "/v1/cache/clean", api.CleanRequest{Kinds: []api.Kind{api.Go}}, &result); err != nil || result.Entries != 1 || result.Bytes != 3 {
		t.Errorf("%+v %+v", err, result)
	}
	g.want(slowPath, "jar")
	if len(r.asked()) != 2 {
		t.Error("what was not cleaned was asked for again")
	}
	if err := g.call(http.MethodPost, "/v1/cache/clean", api.CleanRequest{}, &result); err != nil || result.Entries != 1 || g.state().Cache.Bytes != 0 {
		t.Errorf("%+v %+v", err, result)
	}
}

// Who sends an archive that is refused gets to know why, although there is more
// of it to send than anybody reads.
func TestARefusedImportSaysWhy(t *testing.T) {
	g := newRig(t)
	for name, body := range map[string]io.Reader{
		"at its beginning": io.MultiReader(strings.NewReader("this is no archive"), io.LimitReader(zeros{}, 64<<20)),
		"in its middle":    io.MultiReader(bytes.NewReader(archiveOf(t, aboutMember(1, 1000))[:1024]), strings.NewReader(strings.Repeat("x", 512)), io.LimitReader(zeros{}, 64<<20)),
	} {
		req, err := http.NewRequest(http.MethodPost, g.admin.URL+"/v1/cache/import", struct{ io.Reader }{body})
		must(t, err)
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("Content-Type", "application/x-tar")
		res, err := plainClient.Do(req)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), api.CodeInvalidArchive) {
			t.Errorf("%s: %s %s", name, res.Status, data)
		}
	}
}

// A browser reads an answer only when it has sent all that it has.
func TestARefusedImportIsReadToItsEnd(t *testing.T) {
	g := newRig(t)
	conn, err := net.Dial("tcp", g.admin.Listener.Addr().String())
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(20*time.Second)))
	const size = 32 << 20
	fmt.Fprintf(conn, "POST /v1/cache/import HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/x-tar\r\nContent-Length: %d\r\n\r\n", testToken, size)
	if _, err := io.CopyN(conn, zeros{}, size); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("%v %+v", err, res)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// An export that fails does not look whole.
func TestAnExportThatFailsIsCutOff(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	g.set(api.Maven, r.inside(""))
	g.want(slowPath, "jar")
	eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
	write(t, g.p.cache.blobPath(sha("jar")), "war")
	req, err := http.NewRequest(http.MethodGet, g.admin.URL+"/v1/cache/export", nil)
	must(t, err)
	req.Header.Set("Authorization", "Bearer "+testToken)
	once := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}} // which does not ask again by itself
	res, err := once.Do(req)
	if err == nil {
		_, err = io.ReadAll(res.Body)
		res.Body.Close()
	}
	if err == nil {
		t.Error("it looks whole")
	}
}

// A slow reader does not keep what others wait for, and one that has stopped
// does not stay for ever.
func TestASlowReaderDoesNotHoldUpOthers(t *testing.T) {
	g := newRig(t)
	content := strings.Repeat("0123456789abcdef", 1<<18) // 4 MiB
	var asked atomic.Int32
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, content)
	}})
	g.set(api.Maven, r.inside(""))
	conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
	must(t, err)
	defer conn.Close()
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", slowPath)
	first, err := bufio.NewReaderSize(conn, 16).ReadString('\n') // and nothing more
	if err != nil || !strings.Contains(first, "200") {
		t.Fatal(first, err)
	}
	g.want(slowPath, content)
	if asked.Load() != 1 {
		t.Errorf("asked %d times", asked.Load())
	}
	eventually(t, "it is kept", func() bool { return g.state().Cache.Entries == 1 })
}

func TestTheTokenIsMadeOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	token, err := ReadOrCreateToken(file)
	if err != nil || len(token) < api.MinToken {
		t.Fatal(token, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}
	if again, err := ReadOrCreateToken(file); err != nil || again != token {
		t.Errorf("%s %v", again, err)
	}
	for _, content := range []string{"", "short", strings.Repeat("x", 40) + "\n" + strings.Repeat("y", 40), strings.Repeat("x ", 40)} {
		write(t, file, content)
		if token, err := ReadOrCreateToken(file); err == nil {
			t.Errorf("%q is a token: %s", content, token)
		}
	}
	if left := filesUnder(t, filepath.Dir(file)); !slices.Equal(left, []string{"token"}) {
		t.Errorf("%v", left)
	}
	if _, err := ReadOrCreateToken(filepath.Join(t.TempDir(), "none", "token")); err == nil {
		t.Error("a directory was made")
	}
}

// Whoever ends the sending half of a connection looks as if it had gone. What
// it gets is whole, or does not look as if it was.
func TestAHalfClosedConnectionGetsNothingThatLooksWhole(t *testing.T) {
	g := newRig(t)
	content := strings.Repeat("0123456789", 100_000)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream") // and no length
		_, _ = io.WriteString(w, content[:len(content)/2])
		_ = http.NewResponseController(w).Flush()
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}, "/example.com/a/@v/list": func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}})
	g.set(api.Maven, r.inside(""))
	g.set(api.Go, r.inside(""))
	for _, path := range []string{slowPath, "/go/example.com/a/@v/list", "/npm/a", "/pypi/simple/a/", "/maven/..", "/go/none.example.com/@latest"} {
		answer := g.rawEnding("GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n", true)
		head, body, _ := strings.Cut(answer, "\r\n\r\n")
		if strings.HasPrefix(head, "HTTP/1.1 200") && (path != slowPath || strings.HasSuffix(body, "0\r\n\r\n")) {
			t.Errorf("%s: %s, %d bytes", path, head, len(body))
		}
	}
	// And in the middle of an answer.
	conn, err := net.Dial("tcp", g.builds.Listener.Addr().String())
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(20*time.Second)))
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", slowPath)
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatal(err, res)
	}
	if _, err := io.CopyN(io.Discard, res.Body, int64(len(content)/2-1)); err != nil {
		t.Fatal(err)
	}
	must(t, conn.(*net.TCPConn).CloseWrite())
	if n, err := io.Copy(io.Discard, res.Body); err != io.ErrUnexpectedEOF || n != 0 {
		t.Errorf("the rest of it: %d bytes, %v", n, err)
	}
}
