package webdeps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func TestSettingsAreKept(t *testing.T) {
	g := newRig(t)
	state := g.state()
	if len(state.Repositories) != 4 || state.Cache.LimitBytes != defaultCacheBytes {
		t.Fatalf("%+v", state)
	}
	for i, kind := range api.Kinds {
		if !reflect.DeepEqual(state.Repositories[i], api.Repository{Kind: kind, FileHosts: []string{}}) {
			t.Errorf("%+v", state.Repositories[i])
		}
	}
	saved := g.set(api.PyPI, api.RepositorySettings{URL: " https://PyPI.org/simple/ ", FileHosts: []string{"Files.PythonHosted.org", "files.pythonhosted.org", "other.example.com:8443"}})
	want := api.Repository{Kind: api.PyPI, URL: "https://pypi.org/simple", FileHosts: []string{"files.pythonhosted.org", "other.example.com:8443"}, UpdatedAt: g.clock.now()}
	if !reflect.DeepEqual(saved, want) {
		t.Errorf("%+v\nwant %+v", saved, want)
	}
	g.set(api.Go, api.RepositorySettings{URL: "https://goproxy.cn", SumDB: "https://sum.golang.org/"})
	g.reopen()
	state = g.state()
	if !reflect.DeepEqual(state.Repositories[2], want) || state.Repositories[1].SumDB != "https://sum.golang.org" || state.Repositories[0].URL != "" {
		t.Errorf("%+v", state.Repositories)
	}
	file := filepath.Join(g.opts.StateDir, "repositories.json")
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info.Mode(), err)
	}
	if info, err := os.Stat(g.opts.StateDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("%v %v", info.Mode(), err)
	}
	// Somebody has made it readable for others.
	must(t, os.Chmod(file, 0o644))
	must(t, os.Chmod(g.opts.StateDir, 0o755))
	g.reopen()
	for name, mode := range map[string]os.FileMode{file: 0o600, g.opts.StateDir: 0o700} {
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", name, info.Mode(), err)
		}
	}
	g.unset(api.PyPI)
	if r := g.state().Repositories[2]; r.URL != "" || len(r.FileHosts) != 0 {
		t.Errorf("%+v", r)
	}
	g.close()
	for _, content := range []string{"", "{", `{"version":2}`, `{"version":1,"repositories":{"rust":{}}}`, `{"version":1,"repositories":{"maven":{"url":"very-secret","account":5}}}`} {
		write(t, file, content)
		if p, err := New(g.opts); err == nil {
			p.Close()
			t.Errorf("%q: it was read", content)
		} else if strings.Contains(err.Error(), "very-secret") {
			t.Errorf("%q: %v", content, err)
		}
	}
}

func TestSettingsThatCannotBe(t *testing.T) {
	g := newRig(t)
	many := func(n int) []string {
		hosts := make([]string, n)
		for i := range hosts {
			hosts[i] = fmt.Sprintf("files%d.example.com", i)
		}
		return hosts
	}
	g.set(api.PyPI, api.RepositorySettings{URL: "https://repo.example.com", FileHosts: many(20)})
	for _, c := range []struct {
		s     api.RepositorySettings
		field string
	}{
		{api.RepositorySettings{URL: "repo.example.com/maven"}, "url"},
		{api.RepositorySettings{URL: "ftp://repo.example.com"}, "url"},
		{api.RepositorySettings{URL: "file:///etc"}, "url"},
		{api.RepositorySettings{URL: "https:repo.example.com"}, "url"},
		{api.RepositorySettings{URL: "https://"}, "url"},
		{api.RepositorySettings{URL: "https:///maven"}, "url"},
		{api.RepositorySettings{URL: "https://someone:very-secret@repo.example.com/"}, "url"},
		{api.RepositorySettings{URL: "https://very-secret@repo.example.com/"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/?token=very-secret"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/?"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/#x"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/#"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/a/../b"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/a//b"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/%2e%2e/b"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/a%2fb"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/a%00"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com:0/"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com:99999/"}, "url"},
		{api.RepositorySettings{URL: "https://repo_example/"}, "url"},
		{api.RepositorySettings{URL: "https://-repo.example.com/"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com\n/"}, "url"},
		{api.RepositorySettings{URL: "https://[fe80::1%25eth0]/"}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com/" + strings.Repeat("a", 2000)}, "url"},
		{api.RepositorySettings{URL: "http://repo.example.com/"}, "url"},
		{api.RepositorySettings{FileHosts: []string{"a.example.com"}}, "url"},
		{api.RepositorySettings{AllowPrivate: true}, "url"},
		{api.RepositorySettings{Account: &api.Account{Type: api.AccountBasic, Username: "a", Secret: "very-secret"}}, "url"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: []string{"https://files.example.com"}}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: []string{"files.example.com/path"}}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: []string{"*.example.com"}}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: []string{""}}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: []string{"u@files.example.com"}}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", FileHosts: many(21)}, "file_hosts"},
		{api.RepositorySettings{URL: "https://repo.example.com", SumDB: "https://sum.golang.org"}, "sumdb"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBasic, Secret: "very-secret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBasic, Username: "a:b", Secret: "very-secret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBasic, Username: "a"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBasic, Username: "a", Secret: "very-secret\r\nX: y"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBearer, Secret: "very secret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBearer, Username: "a", Secret: "very-secret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountBearer, Secret: "very-sécret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: "digest", Username: "a", Secret: "very-secret"}}, "account"},
		{api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Secret: "very-secret"}}, "account"},
	} {
		for _, path := range []string{"", "/test"} {
			method, in := http.MethodPut, any(c.s)
			if path != "" {
				method, in = http.MethodPost, api.TestRequest{Settings: &c.s}
			}
			err := g.call(method, "/v1/repositories/maven"+path, in, nil)
			if path != "" && c.s.URL == "" && err == nil {
				t.Errorf("%+v was tested", c.s)
				continue
			}
			if err == nil || err.Code != api.CodeInvalidRepository || err.Details["field"] != c.field {
				t.Errorf("%+v: %+v", c.s, err)
			} else if text := fmt.Sprintf("%+v", err); strings.Contains(text, "secret") || strings.Contains(text, "example.com") {
				t.Errorf("%+v: it repeats what was entered: %s", c.s, text)
			}
		}
	}
	if len(g.state().Repositories[0].URL) != 0 || strings.Contains(g.log.String(), "secret") {
		t.Errorf("%+v %s", g.state(), g.log)
	}
	for _, kind := range []string{"", "rust", "Maven", "maven%2f", "%2e%2e"} {
		if err := g.call(http.MethodPut, "/v1/repositories/"+kind, api.RepositorySettings{}, nil); err == nil {
			t.Errorf("kind %q", kind)
		}
	}
	for _, good := range []string{"https://repo.example.com", "https://repo.example.com:8443/a/b-c_d~e.f", "https://10.0.0.1/x", "https://[fd00::1]:8443/x", "https://localhost/x", "https://repo.example.com/api/npm/a%20b"} {
		g.set(api.NPM, api.RepositorySettings{URL: good})
	}
}

func TestAccountsGoInAndDoNotComeOut(t *testing.T) {
	g := newRig(t)
	const secret = "very-secret-word"
	s := api.RepositorySettings{URL: "https://repo.example.com/maven", Account: &api.Account{Type: api.AccountBasic, Username: "someone-in-particular", Secret: secret}}
	if r := g.set(api.Maven, s); !r.Account.Saved || r.Account.Type != api.AccountBasic {
		t.Errorf("%+v", r.Account)
	}
	s.Account = &api.Account{Type: api.AccountBearer, Secret: secret + "-token"}
	s.URL = "https://npm.example.com"
	g.set(api.NPM, s)
	g.get(slowPath)
	g.get("/npm/a")
	_ = g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{}, nil)
	for _, path := range []string{"/v1/state", "/v1/problems", "/v1/cache/export"} {
		req, err := http.NewRequest(http.MethodGet, g.admin.URL+path, nil)
		must(t, err)
		req.Header.Set("Authorization", "Bearer "+testToken)
		res, err := plainClient.Do(req)
		must(t, err)
		var b strings.Builder
		must(t, res.Write(&b))
		if res.Body.Close(); strings.Contains(b.String(), secret) || strings.Contains(b.String(), "someone-in-particular") {
			t.Errorf("%s: %s", path, b.String())
		}
	}
	if text := g.log.String(); strings.Contains(text, "secret") || strings.Contains(text, "someone") {
		t.Error(text)
	}
	// It stays where the settings are, with those who may read it.
	for _, name := range filesUnder(t, g.opts.StateDir) {
		data, err := os.ReadFile(filepath.Join(g.opts.StateDir, name))
		must(t, err)
		info, err := os.Stat(filepath.Join(g.opts.StateDir, name))
		must(t, err)
		if strings.Contains(string(data), secret) && (name != "repositories.json" || info.Mode().Perm() != 0o600) {
			t.Errorf("it is in %s, %v", name, info.Mode())
		}
	}
}

// Who may change settings, but may not read the account, must not be able to
// have it sent somewhere.
func TestAnAccountStaysWithItsAddress(t *testing.T) {
	g := newRig(t)
	account := &api.Account{Type: api.AccountBasic, Username: "someone", Secret: "very-secret"}
	g.set(api.Maven, api.RepositorySettings{URL: "https://repo.example.com/maven", Account: account})
	for _, url := range []string{"https://evil.example.com/maven", "https://repo.example.com:8443/maven", "http://repo.example.com/maven", "http://repo.example.com:443/maven"} {
		s := api.RepositorySettings{URL: url, AllowPrivate: true}
		for path, in := range map[string]any{"": s, "/test": api.TestRequest{Settings: &s}} {
			method := http.MethodPut
			if path != "" {
				method = http.MethodPost
			}
			if err := g.call(method, "/v1/repositories/maven"+path, in, nil); err == nil || err.Code != api.CodeAccountElsewhere {
				t.Errorf("%s%s: %+v", url, path, err)
			}
		}
	}
	if up := g.p.settings.upstream(api.Maven); up.account == "" || up.base.Host != "repo.example.com" {
		t.Errorf("%+v", up)
	}
	// Another path, and the same host written differently, are the same place.
	for _, url := range []string{"https://repo.example.com/other", "https://REPO.example.com:443/other"} {
		if r := g.set(api.Maven, api.RepositorySettings{URL: url}); !r.Account.Saved {
			t.Errorf("%+v", r)
		}
		if up := g.p.settings.upstream(api.Maven); up.account == "" {
			t.Errorf("%s: no account", url)
		}
	}
	// It is dropped with the address, and when that is said.
	g.unset(api.Maven)
	if r := g.set(api.Maven, api.RepositorySettings{URL: "https://repo.example.com/maven"}); r.Account.Saved {
		t.Errorf("%+v", r)
	}
	g.set(api.Maven, api.RepositorySettings{URL: "https://repo.example.com/maven", Account: account})
	if r := g.set(api.Maven, api.RepositorySettings{URL: "https://evil.example.com/maven", Account: &api.Account{Type: api.AccountNone}}); r.Account.Saved {
		t.Errorf("%+v", r)
	}
	data, err := os.ReadFile(filepath.Join(g.opts.StateDir, "repositories.json"))
	if err != nil || strings.Contains(string(data), "very-secret") {
		t.Errorf("%v %s", err, data)
	}
	// A file that says otherwise does not make it so.
	g.close()
	write(t, filepath.Join(g.opts.StateDir, "repositories.json"), `{"version":1,"repositories":{"maven":{"url":"https://evil.example.com","account":{"type":"basic","username":"a","secret":"b","origin":"https://repo.example.com:443"}}}}`)
	g.open()
	if up := g.p.settings.upstream(api.Maven); up.account != "" {
		t.Error("an account goes to another address than it was entered for")
	}
}

func TestSettingsThatCannotBeWrittenDoNotCount(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes everywhere")
	}
	g := newRig(t)
	g.set(api.Maven, api.RepositorySettings{URL: "https://repo.example.com"})
	must(t, os.Chmod(g.opts.StateDir, 0o500))
	err := g.call(http.MethodPut, "/v1/repositories/maven", api.RepositorySettings{URL: "https://other.example.com"}, nil)
	must(t, os.Chmod(g.opts.StateDir, 0o700))
	if err == nil || err.Code != "INTERNAL" || strings.Contains(err.Message, g.opts.StateDir) {
		t.Errorf("%+v", err)
	}
	if r := g.state().Repositories[0]; r.URL != "https://repo.example.com" || g.p.settings.upstream(api.Maven).base.Host != "repo.example.com" {
		t.Errorf("%+v", r)
	}
}

// What one repository said about its own does not count for another.
func TestAnotherRepositoryIsAskedAnew(t *testing.T) {
	g := newRig(t)
	versioned := func(version string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("ETag", `"same"`)
			if req.Header.Get("If-None-Match") != "" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			fmt.Fprint(w, version)
		}
	}
	one := newRepo(t, map[string]any{"/example.com/a/@v/list": versioned("v1.0.0\n"), "/example.com/a/@v/v1.0.0.mod": "one"})
	two := newRepo(t, map[string]any{"/example.com/a/@v/list": versioned("v2.0.0\n"), "/example.com/a/@v/v1.0.0.mod": "two"})
	g.set(api.Go, one.inside(""))
	g.want("/go/example.com/a/@v/list", "v1.0.0\n")
	g.want("/go/example.com/a/@v/v1.0.0.mod", "one")
	g.set(api.Go, two.inside(""))
	g.want("/go/example.com/a/@v/list", "v2.0.0\n")
	g.want("/go/example.com/a/@v/v1.0.0.mod", "one") // which never changes
}

func TestConnectionTests(t *testing.T) {
	page := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>sign in</html>")
	}
	ok := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "here it is") }
	status := func(code int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	const (
		mavenPage = "/org/apache/maven/plugins/maven-metadata.xml"
		mavenFile = "/junit/junit/4.13.2/junit-4.13.2.pom"
		goPage    = "/golang.org/x/text/@v/list"
		goFile    = "/rsc.io/quote/@v/v1.5.2.zip"
	)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	silent := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-hang:
		case <-r.Context().Done():
		}
	}
	endless := func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, metadataXML)
		_, _ = io.CopyN(w, zeros{}, maxProbe)
	}
	other := newRepo(t, map[string]any{"/x": "file"})
	lead := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.at("files.test")+"/x", http.StatusFound)
	}
	doc := func(address string) string {
		return npmDoc("once", map[string]string{"1.0.0": "x"}, func(string) string { return address })
	}
	for _, c := range []struct {
		name    string
		kind    api.Kind
		files   map[string]any
		code    string
		ok      bool
		missing bool
	}{
		{"maven", api.Maven, map[string]any{mavenPage: metadataXML, mavenFile: "<project/>"}, api.CheckOK, true, false},
		{"maven without that file", api.Maven, map[string]any{mavenPage: metadataXML}, api.CheckOK, true, false},
		{"maven with files elsewhere", api.Maven, map[string]any{mavenPage: metadataXML, mavenFile: lead}, api.CheckFileHost, false, true},
		{"maven of one's own, or anything else", api.Maven, map[string]any{"/": ok}, api.CheckAnswers, false, false},
		{"maven that does not list", api.Maven, map[string]any{"/": status(403)}, api.CheckAnswers, false, false},
		{"nothing", api.Maven, map[string]any{}, api.CheckNotFound, false, false},
		{"a page to sign in", api.Maven, map[string]any{mavenPage: page}, api.CheckNotRepository, false, false},
		{"a wrong account", api.Maven, map[string]any{mavenPage: status(401)}, api.CheckUnauthorized, false, false},
		{"a repository that fails", api.Maven, map[string]any{mavenPage: status(500)}, api.CheckError, false, false},
		{"a root that fails", api.Maven, map[string]any{"/": status(503)}, api.CheckError, false, false},
		{"a repository that is busy", api.Maven, map[string]any{mavenPage: status(429)}, api.CheckError, false, false},
		{"silence", api.Maven, map[string]any{mavenPage: silent}, api.CheckTimeout, false, false},
		{"go", api.Go, map[string]any{goPage: "v0.3.0\nv0.3.1\n", goFile: "zip"}, api.CheckOK, true, false},
		{"go with files elsewhere", api.Go, map[string]any{goPage: "v0.3.0\n", goFile: lead}, api.CheckFileHost, false, true},
		{"go of one's own, or anything else", api.Go, map[string]any{"/": ok}, api.CheckAnswers, false, false},
		{"no go", api.Go, map[string]any{goPage: page}, api.CheckNotRepository, false, false},
		{"npm", api.NPM, map[string]any{"/once": jsonType(doc("/once/-/once-1.0.0.tgz")), "/once/-/once-1.0.0.tgz": "x"}, api.CheckOK, true, false},
		{"npm with files elsewhere", api.NPM, map[string]any{"/once": jsonType(doc(other.at("files.test") + "/x"))}, api.CheckFileHost, false, true},
		{"npm that leads elsewhere", api.NPM, map[string]any{"/once": jsonType(doc("/y")), "/y": lead}, api.CheckFileHost, false, true},
		{"npm of one's own", api.NPM, map[string]any{"/-/ping": ok}, api.CheckAnswers, true, false},
		{"no npm", api.NPM, map[string]any{"/once": page}, api.CheckNotRepository, false, false},
		{"npm without versions", api.NPM, map[string]any{"/once": jsonType(`{}`)}, api.CheckNotRepository, false, false},
		{"pypi", api.PyPI, map[string]any{"/six/": typed("text/html", `<a href="/f/six-1.whl">x</a>`), "/f/six-1.whl": "x"}, api.CheckOK, true, false},
		{"pypi with files elsewhere", api.PyPI, map[string]any{"/six/": typed(simpleJSON, `{"meta":{"api-version":"1.0"},"files":[{"url":"`+other.at("files.test")+`/x.whl"}]}`)}, api.CheckFileHost, false, true},
		{"npm that wants an account", api.NPM, map[string]any{"/-/ping": status(401)}, api.CheckAnswers, false, false},
		{"pypi of one's own, or anything else", api.PyPI, map[string]any{"/": ok}, api.CheckAnswers, false, false},
		{"no pypi", api.PyPI, map[string]any{"/six/": page}, api.CheckNotRepository, false, false},
		{"no end", api.Maven, map[string]any{mavenPage: endless}, api.CheckNotRepository, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newRig(t, func(o *Options) {
				if c.code == api.CheckTimeout {
					o.limits.test = 300 * time.Millisecond
				}
			})
			r := newRepo(t, c.files)
			s := r.inside("")
			var check api.Check
			if err := g.call(http.MethodPost, "/v1/repositories/"+string(c.kind)+"/test", api.TestRequest{Settings: &s}, &check); err != nil {
				t.Fatal(err)
			}
			if check.Code != c.code || check.OK != c.ok || !check.At.Equal(g.clock.now()) || (check.Message == "") != (c.code == api.CheckOK) {
				t.Errorf("%+v", check)
			}
			if c.missing != reflect.DeepEqual(check.MissingHosts, []string{other.host("files.test")}) {
				t.Errorf("%+v", check)
			}
			for _, r := range g.state().Repositories {
				if r.URL != "" || r.Check != nil {
					t.Errorf("a test left %+v", r)
				}
			}
			if g.state().Cache.Entries != 0 || len(g.problemList()) != 0 {
				t.Error("a test left something")
			}
			// What it says is missing is all that is missing.
			if c.missing {
				s.FileHosts = check.MissingHosts
				if err := g.call(http.MethodPost, "/v1/repositories/"+string(c.kind)+"/test", api.TestRequest{Settings: &s}, &check); err != nil || check.Code != api.CheckOK {
					t.Errorf("%+v %+v", err, check)
				}
			}
		})
	}
}

func TestConnectionTestsOfTheChecksumDatabase(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/go/golang.org/x/text/@v/list": "v0.3.0\n", "/sums/latest": "go.sum database tree\n5\n"})
	test := func(sums string) api.Check {
		s := r.inside("/go")
		s.SumDB = r.at("sum.test") + sums
		var check api.Check
		if err := g.call(http.MethodPost, "/v1/repositories/go/test", api.TestRequest{Settings: &s}, &check); err != nil {
			t.Fatal(err)
		}
		return check
	}
	if c := test("/sums"); c.Code != api.CheckOK {
		t.Errorf("%+v", c)
	}
	if c := test("/none"); c.OK || !strings.HasPrefix(c.Message, "checksum database: ") {
		t.Errorf("%+v", c)
	}
	r.put("/sums/latest", "something else")
	if c := test("/sums"); c.Code != api.CheckNotRepository || !strings.HasPrefix(c.Message, "checksum database: ") {
		t.Errorf("%+v", c)
	}
}

func TestConnectionTestsOfWhatIsSaved(t *testing.T) {
	g := newRig(t)
	var check api.Check
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{}, &check); err != nil || check.OK || check.Code != api.CheckNotConfigured {
		t.Errorf("%+v %+v", err, check)
	}
	r := newRepo(t, map[string]any{"/org/apache/maven/plugins/maven-metadata.xml": metadataXML})
	s := r.inside("")
	s.Account = &api.Account{Type: api.AccountBearer, Secret: "a-token"}
	g.set(api.Maven, s)
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{}, &check); err != nil || !check.OK {
		t.Errorf("%+v %+v", err, check)
	}
	for _, req := range r.taken() {
		if req.Header.Get("Authorization") != "Bearer a-token" {
			t.Errorf("%v", req.Header)
		}
	}
	if c := g.state().Repositories[0].Check; c == nil || !c.OK {
		t.Errorf("%+v", c)
	}
	// Those of other settings are not kept.
	wrong := r.inside("/nothing")
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{Settings: &wrong}, &check); err != nil || check.OK {
		t.Errorf("%+v %+v", err, check)
	}
	if c := g.state().Repositories[0].Check; c == nil || !c.OK {
		t.Errorf("%+v", c)
	}
	r.taken()
	// Settings that are not saved are tested with the saved account.
	s.Account = nil
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{Settings: &s}, &check); err != nil || !check.OK {
		t.Errorf("%+v %+v", err, check)
	}
	for _, req := range r.taken() {
		if req.Header.Get("Authorization") != "Bearer a-token" {
			t.Errorf("%v", req.Header)
		}
	}
	g.set(api.Maven, s)
	if c := g.state().Repositories[0].Check; c != nil {
		t.Errorf("the test of other settings: %+v", c)
	}
	for name, want := range map[string]string{"127.0.0.1": api.CheckAddress, "": api.CheckDNS} {
		if name != "" {
			g.p.opts.resolve = func(context.Context, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(name)}, nil
			}
			g.p.opts.reach = nil
		} else {
			g.p.opts.resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, &net.DNSError{IsNotFound: true} }
		}
		other := api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountNone}}
		if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{Settings: &other}, &check); err != nil || check.Code != want || check.Host != "repo.example.com" {
			t.Errorf("%q: %+v %+v", name, err, check)
		}
	}
	g.p.opts.resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("very-secret") }
	other := api.RepositorySettings{URL: "https://repo.example.com", Account: &api.Account{Type: api.AccountNone}}
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{Settings: &other}, &check); err != nil || check.Code != api.CheckUnreachable || strings.Contains(check.Message, "secret") {
		t.Errorf("%+v %+v", err, check)
	}
}

func TestTheLogHasRoomAgain(t *testing.T) {
	var r ration
	now := time.Now()
	for _, c := range []struct {
		after time.Duration
		lines int
	}{{0, logBurst}, {0, 0}, {3 * logEvery, 3}, {24 * time.Hour, logBurst}, {-time.Hour, 0}, {logEvery, 1}} {
		now = now.Add(c.after)
		n := 0
		for r.allows(now) {
			n++
		}
		if n != c.lines {
			t.Errorf("after %v: %d lines, want %d", c.after, n, c.lines)
		}
	}
}

// The settings may be others by the time that a test is over.
func TestAConnectionTestOfWhatWasSaved(t *testing.T) {
	g := newRig(t)
	var next api.RepositorySettings
	r := newRepo(t, map[string]any{"/org/apache/maven/plugins/maven-metadata.xml": func(w http.ResponseWriter, _ *http.Request) {
		g.clock.advance(time.Second)
		g.set(api.Maven, next)
		fmt.Fprint(w, metadataXML)
	}})
	next = r.inside("/other")
	g.set(api.Maven, r.inside(""))
	var check api.Check
	if err := g.call(http.MethodPost, "/v1/repositories/maven/test", api.TestRequest{}, &check); err != nil || !check.OK {
		t.Errorf("%+v %+v", err, check)
	}
	if v := g.state().Repositories[0]; v.Check != nil || !strings.HasSuffix(v.URL, "/other") {
		t.Errorf("%+v", v)
	}
}

func TestTheLastProblemIsThatOfTheSettings(t *testing.T) {
	g := newRig(t)
	g.get(slowPath)
	g.p.note(httptest.NewRequest(http.MethodGet, slowPath, nil), api.Maven, noRoom())
	if v := g.state().Repositories[0]; v.LastProblem != nil {
		t.Errorf("there is no repository: %+v", v.LastProblem)
	}
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }})
	g.clock.advance(time.Second)
	if v := g.set(api.Maven, r.inside("")); v.LastProblem != nil {
		t.Errorf("%+v", v.LastProblem)
	}
	g.get(slowPath)
	if p := g.state().Repositories[0].LastProblem; p == nil || p.Code != api.ProblemUnauthorized || p.Path != slowPath || p.Count != 1 || p.Client != "127.0.0.1" {
		t.Errorf("%+v", p)
	}
	g.get(slowPath)
	if p := g.state().Repositories[0].LastProblem; p == nil || p.Count != 2 {
		t.Errorf("%+v", p)
	}
	g.clock.advance(time.Second)
	if v := g.set(api.Maven, r.inside("/other")); v.LastProblem != nil {
		t.Errorf("%+v", v.LastProblem)
	}
	var list []api.Problem
	if err := g.call(http.MethodGet, "/v1/problems?client=127.0.0.1&since=2026-11-25T12:00:00.5Z", nil, &list); err != nil || len(list) != 1 || list[0].Count != 2 {
		t.Errorf("%+v %+v", err, list)
	}
	if err := g.call(http.MethodGet, "/v1/problems?client=10.0.0.1", nil, &list); err != nil || len(list) != 0 || list == nil {
		t.Errorf("%+v %+v", err, list)
	}
	if err := g.call(http.MethodGet, "/v1/problems?since=yesterday", nil, &list); err == nil || err.Code != api.CodeInvalidRequest {
		t.Errorf("%+v", err)
	}
	for i := range 2 * keepProblems {
		g.get(fmt.Sprintf("/go/example.com/a%d/@v/list", i))
	}
	if list := g.problemList(); len(list) != keepProblems {
		t.Errorf("%d are kept", len(list))
	}
	// A build does not fill the log.
	if n := strings.Count(g.log.String(), "not-configured"); n > logBurst+5 {
		t.Errorf("%d lines in the log", n)
	}
	var problem api.Problem
	data, err := json.Marshal(g.problemList()[0])
	must(t, err)
	must(t, json.Unmarshal(data, &problem))
}
