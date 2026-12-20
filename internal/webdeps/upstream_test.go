package webdeps

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webdeps"
)

func TestPlacesOfAddresses(t *testing.T) {
	for text, want := range map[string]place{
		"1.1.1.1": placePublic, "104.18.18.12": placePublic, "172.32.0.1": placePublic, "172.15.255.255": placePublic, "100.63.255.255": placePublic, "100.128.0.1": placePublic, "198.17.0.1": placePublic, "198.20.0.1": placePublic,
		"2606:4700::6812:120c": placePublic, "2a04:4e42::223": placePublic, "64:ff9b::1.1.1.1": placePublic, "2002:0101:0101::1": placePublic, "::ffff:1.1.1.1": placePublic,
		"10.0.0.1": placeInside, "172.16.0.1": placeInside, "172.31.255.255": placeInside, "192.168.1.1": placeInside, "100.64.0.1": placeInside, "100.127.255.255": placeInside, "198.18.0.1": placeInside, "198.19.255.255": placeInside,
		"fc00::1": placeInside, "fdff::1": placeInside, "::ffff:10.0.0.1": placeInside, "64:ff9b::10.0.0.1": placeInside, "2002:0a00:0001::1": placeInside,
		"127.0.0.1": placeNowhere, "127.1.2.3": placeNowhere, "0.0.0.0": placeNowhere, "0.1.2.3": placeNowhere, "169.254.169.254": placeNowhere, "169.254.0.1": placeNowhere, "224.0.0.1": placeNowhere, "255.255.255.255": placeNowhere,
		"240.0.0.1": placeNowhere, "192.0.0.192": placeNowhere, "192.0.2.1": placeNowhere, "198.51.100.1": placeNowhere, "203.0.113.1": placeNowhere, "100.100.100.200": placeNowhere, "168.63.129.16": placeNowhere,
		"::": placeNowhere, "::1": placeNowhere, "::127.0.0.1": placeNowhere, "fe80::1": placeNowhere, "fe80::1%eth0": placeNowhere, "fec0::1": placeNowhere, "ff02::1": placeNowhere, "2001:db8::1": placeNowhere, "2001::1": placeNowhere, "100::1": placeNowhere,
		"::ffff:127.0.0.1": placeNowhere, "::ffff:169.254.169.254": placeNowhere, "64:ff9b::169.254.169.254": placeNowhere, "64:ff9b::7f00:1": placeNowhere, "2002:7f00:0001::1": placeNowhere, "2002:a9fe:a9fe::1": placeNowhere,
		"64:ff9b:1::1": placeNowhere, "fd00:ec2::254": placeNowhere, "fd20:ce::254": placeNowhere,
	} {
		if got := placeOf(netip.MustParseAddr(text)); got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
	if placeOf(netip.Addr{}) != placeNowhere {
		t.Error("no address is a place")
	}
}

// What the settings allow is all that is allowed, for a name as for an address.
func TestOnlyPublicAddressesUnlessTheSettingsSayOtherwise(t *testing.T) {
	g := newRig(t, func(o *Options) { o.reach = nil; o.Forbidden = []netip.Prefix{netip.MustParsePrefix("10.213.0.0/16")} })
	for _, c := range []struct {
		host, address string
		private       bool
		allowed       bool
	}{
		{"repo.example.com", "1.1.1.1", false, true},
		{"repo.example.com", "10.0.0.5", false, false},
		{"repo.example.com", "10.0.0.5", true, true},
		{"repo.example.com", "10.213.0.5", true, false}, // another service's network
		{"repo.example.com", "::ffff:10.213.0.5", true, false},
		{"repo.example.com", "127.0.0.1", false, false},
		{"repo.example.com", "127.0.0.1", true, false},
		{"repo.example.com", "169.254.169.254", true, false},
		{"repo.example.com", "fd00:ec2::254", true, false},
		{"repo.example.com", "::ffff:169.254.169.254", true, false},
		{"127.0.0.1", "", true, false},
		{"[::1]", "", true, false},
		{"169.254.169.254", "", true, false},
		{"10.0.0.5", "", false, false},
		{"10.0.0.5", "", true, true},
	} {
		d := dialer{private: c.private, forbidden: g.opts.Forbidden, timeout: 50 * time.Millisecond, resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(c.address)}, nil
		}}
		conn, err := d.dial(context.Background(), "tcp", strings.TrimSuffix(c.host, ":9")+":9")
		if err == nil {
			conn.Close()
		}
		var refused *addressError
		if errors.As(err, &refused) == c.allowed {
			t.Errorf("%s at %q, private=%v: %v", c.host, c.address, c.private, err)
		}
	}
	// Through the proxy, where it is said to be.
	r := newRepo(t, map[string]any{})
	g.names["inside.example.com"] = "127.0.0.1"
	s := api.RepositorySettings{URL: r.at("inside.example.com"), AllowPrivate: true}
	g.set(api.Maven, s)
	g.refuse(slowPath, http.StatusFailedDependency, "is at an address that is not allowed")
	if p := g.lastProblem(api.ProblemAddress); p.Host != r.host("inside.example.com") {
		t.Errorf("%+v", p)
	}
	if len(r.asked()) != 0 {
		t.Error("it was asked")
	}
}

// One address that is not allowed among others that are is no accident.
func TestAllAddressesOfANameAreLookedAt(t *testing.T) {
	for _, list := range [][]string{{"1.1.1.1", "127.0.0.1"}, {"127.0.0.1", "1.1.1.1"}, {"2606:4700::1", "10.0.0.1"}} {
		d := dialer{timeout: time.Second, resolve: func(context.Context, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, text := range list {
				out = append(out, netip.MustParseAddr(text))
			}
			return out, nil
		}}
		var refused *addressError
		if _, err := d.dial(context.Background(), "tcp", "repo.example.com:443"); !errors.As(err, &refused) {
			t.Errorf("%v: %v", list, err)
		}
	}
}

// A name that means something else the second time gets nowhere: it is asked
// for once for a connection.
func TestNamesAreResolvedOncePerConnection(t *testing.T) {
	r := newRepo(t, map[string]any{})
	asked := 0
	u, _ := url.Parse(r.URL)
	d := dialer{timeout: time.Second, reach: func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.1") }, resolve: func(context.Context, string) ([]netip.Addr, error) {
		asked++
		if asked > 1 {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
	conn, err := d.dial(context.Background(), "tcp", "repo.example.com:"+u.Port())
	if err != nil || asked != 1 {
		t.Fatal(err, asked)
	}
	conn.Close()
}

func TestTheNextAddressIsTried(t *testing.T) {
	r := newRepo(t, map[string]any{})
	u, _ := url.Parse(r.URL)
	d := dialer{timeout: 2 * time.Second, reach: func(a netip.Addr) bool { return true }, resolve: func(context.Context, string) ([]netip.Addr, error) {
		// The first has nobody who listens.
		return []netip.Addr{netip.MustParseAddr("::1"), netip.MustParseAddr("127.0.0.254"), netip.MustParseAddr("127.0.0.1")}, nil
	}}
	conn, err := d.dial(context.Background(), "tcp", "repo.example.com:"+u.Port())
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestRedirectsAreFollowedWithinTheSettings(t *testing.T) {
	g := newRig(t)
	other := newRepo(t, map[string]any{"/a.jar": "from there", "/b.jar": "from there"})
	secret := newRepo(t, map[string]any{"/x": "secret"})
	r := newRepo(t, map[string]any{"/files/a.jar": "from here"})
	to := func(target string, status int) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", target)
			w.WriteHeader(status)
			fmt.Fprint(w, "<html>moved</html>")
		}
	}
	path := func(n int) string { return fmt.Sprintf("/org/x/a/%d/a-%d.jar", n, n) }
	s := r.inside("")
	s.FileHosts = []string{other.host("files.test")}
	g.set(api.Maven, s)
	for i, c := range []struct {
		target string
		status int
		body   string
		code   string
		host   string
	}{
		{r.at("repo.test") + "/files/a.jar", 302, "from here", "", ""},
		{"/files/a.jar", 301, "from here", "", ""},
		{"../../../../files/a.jar#fragment", 307, "from here", "", ""},
		{other.at("files.test") + "/a.jar", 308, "from there", "", ""},
		{other.at("FILES.test") + "/b.jar", 303, "from there", "", ""},
		{secret.at("secret.test") + "/x", 302, "", api.ProblemFileHost, secret.host("secret.test")},
		{"http://169.254.169.254/latest/meta-data/", 302, "", api.ProblemFileHost, "169.254.169.254"},
		{"http://localhost/x", 302, "", api.ProblemFileHost, "localhost"},
		{"http://repo.test/x", 302, "", api.ProblemFileHost, "repo.test"}, // another port
		{strings.Replace(other.at("files.test"), "http://", "http://u:p@", 1) + "/a.jar", 302, "", api.ProblemFileHost, other.host("files.test")},
		{"file:///etc/passwd", 302, "", api.ProblemBadAnswer, r.host("repo.test")},
		{"gopher://repo.test/x", 302, "", api.ProblemBadAnswer, r.host("repo.test")},
		{"", 302, "", api.ProblemBadAnswer, r.host("repo.test")},
		{"http://[broken", 302, "", api.ProblemBadAnswer, r.host("repo.test")},
		{path(14), 302, "", api.ProblemBadAnswer, r.host("repo.test")}, // to itself
	} {
		r.put(path(i), to(c.target, c.status))
		a := g.get("/maven" + path(i))
		if c.code == "" {
			if a.status != http.StatusOK || a.body != c.body {
				t.Errorf("%s: %d %q", c.target, a.status, a.body)
			}
			continue
		}
		if a.status == http.StatusOK || strings.Contains(a.body, "secret") || strings.Contains(a.body+a.reason, "169.254") {
			t.Errorf("%s: %d %q", c.target, a.status, a.body)
		}
		if p := g.lastProblem(c.code); p.Host != c.host {
			t.Errorf("%s: %+v", c.target, p)
		}
	}
	if len(secret.asked()) != 0 {
		t.Error("it was asked")
	}
}

// secure is a proxy that trusts a repository's certificate.
func secureRig(t *testing.T, repos ...*repo) *rig {
	return newRig(t, func(o *Options) {
		o.Roots = x509.NewCertPool()
		for _, r := range repos {
			o.Roots.AddCert(r.Certificate())
		}
		o.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
	})
}

func TestTheAccountGoesToTheRepositoryAndNowhereElse(t *testing.T) {
	r := newSecureRepo(t, map[string]any{})
	other := newSecureRepo(t, map[string]any{"/a.jar": "from there"})
	plainHost := newRepo(t, map[string]any{"/a.jar": "from there"})
	g := secureRig(t, r, other)
	s := api.RepositorySettings{
		URL: r.at("example.com") + "/maven2", FileHosts: []string{other.host("example.com"), plainHost.host("plain.test")}, AllowPrivate: true,
		Account: &api.Account{Type: api.AccountBasic, Username: "someone", Secret: "very-secret"},
	}
	g.set(api.Maven, s)
	r.put("/maven2/org/x/a/1.0/a-1.0.jar", "jar")
	r.put("/elsewhere/a.jar", "moved")
	for i, target := range []string{"/elsewhere/a.jar", other.at("example.com") + "/a.jar", plainHost.at("plain.test") + "/a.jar", r.at("EXAMPLE.com") + "/elsewhere/a.jar"} {
		r.put(fmt.Sprintf("/maven2/org/x/b/%d/b-%d.jar", i, i), func(w http.ResponseWriter, req *http.Request) { http.Redirect(w, req, target, http.StatusFound) })
	}
	g.want("/maven/org/x/a/1.0/a-1.0.jar", "jar")
	for i, body := range []string{"moved", "from there", "from there", "moved"} {
		g.want(fmt.Sprintf("/maven/org/x/b/%d/b-%d.jar", i, i), body)
	}
	for _, req := range r.taken() {
		if user, password, ok := req.BasicAuth(); !ok || user != "someone" || password != "very-secret" || req.ProtoMajor != 2 {
			t.Errorf("%s: %v", req.URL, req.Header)
		}
	}
	for _, req := range append(other.taken(), plainHost.taken()...) {
		if req.Header.Get("Authorization") != "" || strings.Contains(fmt.Sprint(req.Header), "secret") {
			t.Errorf("%s: %v", req.URL, req.Header)
		}
	}
	// A token.
	s.Account = &api.Account{Type: api.AccountBearer, Secret: "a-token"}
	g.set(api.Maven, s)
	r.put("/maven2/org/x/a/2.0/a-2.0.jar", "jar")
	g.want("/maven/org/x/a/2.0/a-2.0.jar", "jar")
	if taken := r.taken(); len(taken) != 1 || taken[0].Header.Get("Authorization") != "Bearer a-token" {
		t.Errorf("%v", taken)
	}
	// None.
	s.Account = &api.Account{Type: api.AccountNone}
	g.set(api.Maven, s)
	r.put("/maven2/org/x/a/3.0/a-3.0.jar", "jar")
	g.want("/maven/org/x/a/3.0/a-3.0.jar", "jar")
	if taken := r.taken(); len(taken) != 1 || taken[0].Header.Get("Authorization") != "" {
		t.Errorf("%v", taken)
	}
}

func TestHostsThatAreAllowed(t *testing.T) {
	g := newRig(t)
	for _, private := range []bool{false, true} {
		up, err := g.p.newUpstream(api.Go, savedRepository{URL: "https://repo.example.com:8443/go", FileHosts: []string{"files.example.com", "other.example.com:9443", "fd00::1"}, SumDB: "https://sum.example.com", AllowPrivate: private})
		must(t, err)
		for address, allowed := range map[string]bool{
			"https://repo.example.com:8443/x": true, "https://REPO.example.com:8443/x": true, "https://repo.example.com/x": false, "https://repo.example.com:443/x": false, "http://repo.example.com:8443/x": private, "http://repo.example.com/x": false,
			"https://files.example.com/x": true, "https://files.example.com:443/x": true, "https://files.example.com:80/x": private, "https://files.example.com:8443/x": false, "http://files.example.com/x": private, "http://files.example.com:443/x": private,
			"https://other.example.com:9443/x": true, "https://other.example.com/x": false, "http://other.example.com/x": false, "https://[fd00::1]/x": true, "https://[fd00::2]/x": false,
			"https://sum.example.com/latest": true, "https://sum.example.com:8443/latest": false,
			"https://example.com/x": false, "https://files.example.com.evil.example/x": false, "https://evilfiles.example.com/x": false, "https://u@files.example.com/x": false, "https://u:p@files.example.com/x": false,
			"ftp://files.example.com/x": false, "file:///x": false, "https:///x": false, "//files.example.com/x": false, "": false,
		} {
			u, err := url.Parse(address)
			must(t, err)
			if f := up.permit(u); (f == nil) != allowed {
				t.Errorf("%s, private=%v: %v", address, private, f)
			}
		}
	}
}

func TestHTTPSDoesNotBecomeHTTP(t *testing.T) {
	r := newSecureRepo(t, map[string]any{})
	insecure := newRepo(t, map[string]any{"/a.jar": "jar"})
	g := secureRig(t, r)
	g.set(api.Maven, api.RepositorySettings{URL: r.at("example.com"), FileHosts: []string{insecure.host("files.test")}})
	r.put("/org/x/a/1.0/a-1.0.jar", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, insecure.at("files.test")+"/a.jar", http.StatusFound)
	})
	g.refuse(slowPath, http.StatusFailedDependency, "not allowed in its settings")
	if p := g.lastProblem(api.ProblemFileHost); !strings.Contains(p.Message, "plain http") {
		t.Errorf("%+v", p)
	}
	if len(insecure.asked()) != 0 {
		t.Error("it was asked")
	}
	// A document that says http of the registry itself means the same registry.
	r.put("/a", jsonType(npmDoc("a", map[string]string{"1.0.0": "tgz"}, func(string) string { return "http://example.com/a/-/a-1.0.0.tgz" })))
	r.put("/a/-/a-1.0.0.tgz", "tgz")
	g.set(api.NPM, api.RepositorySettings{URL: r.at("example.com")})
	g.get("/npm/a")
	g.want("/npm/a/-/a-1.0.0.tgz", "tgz")
}

func TestCertificatesAreChecked(t *testing.T) {
	r := newSecureRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	g := newRig(t, func(o *Options) { o.Roots = x509.NewCertPool() })
	g.set(api.Maven, api.RepositorySettings{URL: r.at("repo.test")})
	g.refuse(slowPath, http.StatusFailedDependency, "no certificate that is trusted here")
	g.lastProblem(api.ProblemTLS)
	trusting := secureRig(t, r)
	trusting.set(api.Maven, api.RepositorySettings{URL: r.at("other-name.test")})
	trusting.refuse(slowPath, http.StatusFailedDependency, "no certificate that is trusted here")
	// Something that does not speak TLS at all.
	insecure := newRepo(t, map[string]any{})
	trusting.set(api.Maven, api.RepositorySettings{URL: strings.Replace(insecure.at("example.com"), "http:", "https:", 1)})
	trusting.refuse(slowPath, http.StatusFailedDependency, "no certificate that is trusted here")
	if len(r.asked())+len(insecure.asked()) != 0 {
		t.Error("it was asked")
	}
}

func TestWhatCannotBeReachedIsSaid(t *testing.T) {
	g := newRig(t)
	nobody, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	port := nobody.Addr().(*net.TCPAddr).Port
	nobody.Close()
	g.set(api.Maven, api.RepositorySettings{URL: fmt.Sprintf("http://repo.test:%d", port), AllowPrivate: true})
	g.refuse(slowPath, http.StatusBadGateway, "the Maven repository cannot be reached")
	g.lastProblem(api.ProblemUnreachable)
	g.set(api.Maven, api.RepositorySettings{URL: "https://unknown.example.com"})
	g.refuse(slowPath, http.StatusFailedDependency, "cannot be reached")
	if p := g.lastProblem(api.ProblemDNS); p.Host != "unknown.example.com" || p.Message != "its name is unknown" {
		t.Errorf("%+v", p)
	}
	g.p.opts.resolve = func(context.Context, string) ([]netip.Addr, error) {
		return nil, &net.DNSError{Err: "server failure", Name: "x", IsTemporary: true}
	}
	g.set(api.Maven, api.RepositorySettings{URL: "https://other.example.com"})
	g.refuse(slowPath, http.StatusBadGateway, "cannot be reached")
	g.lastProblem(api.ProblemDNS)
	g.p.opts.resolve = func(context.Context, string) ([]netip.Addr, error) { return nil, nil }
	g.set(api.Maven, api.RepositorySettings{URL: "https://another.example.com"})
	g.refuse(slowPath, http.StatusFailedDependency, "cannot be reached")
	if text := g.log.String(); strings.Contains(text, "server failure") {
		t.Errorf("an error's own text is in the log: %s", text)
	}
}

// Nothing of a build's request goes to the repository but the path, and nothing
// of the repository's answer comes back but the content.
func TestHeadersAreNotPassedOn(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{})
	answer := func(media, body string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			for name, value := range map[string]string{
				"Set-Cookie": "session=secret", "Server": "Nexus/3", "X-Internal": "host-17", "Www-Authenticate": "Basic", "Link": "<http://inside>", "Location": "http://inside", "Strict-Transport-Security": "max-age=1",
				"Content-Security-Policy": "x", "Npm-Notice": "x", "Content-Disposition": "attachment; filename=x", "Clear-Site-Data": "*", "Via": "1.1 cache", "X-Served-By": "cache-1", "Cache-Control": "private", "Etag": `"theirs"`,
			} {
				w.Header().Set(name, value)
			}
			w.Header().Set("Content-Type", media)
			fmt.Fprint(w, body)
		}
	}
	r.put("/org/x/a/1.0/a-1.0.jar", answer("application/x-evil", "jar"))
	r.put("/org/x/a/maven-metadata.xml", answer("text/xml", metadataXML))
	r.put("/example.com/a/@v/list", answer("text/plain", "v1.0.0\n"))
	r.put("/example.com/a/@v/v1.0.0.zip", answer("text/plain", "zip"))
	r.put("/a", answer("application/json", `{"versions":{}}`))
	r.put("/a/-/a-1.0.0.tgz", answer("text/plain", "tgz"))
	r.put("/six/", answer("text/html", `<a href="/files/six-1.whl">x</a>`))
	r.put("/files/six-1.whl", answer("text/plain", "wheel"))
	for _, kind := range api.Kinds {
		g.set(kind, r.inside(""))
	}
	sent := []string{
		"Authorization", "Bearer stolen", "Cookie", "a=b", "X-Forwarded-For", "1.2.3.4", "Proxy-Authorization", "Basic x", "User-Agent", "evil/1.0", "Referer", "http://x", "Accept", "x/y", "Accept-Encoding", "br", "Range", "bytes=0-0",
		"If-None-Match", "*", "If-Modified-Since", "Wed, 25 Nov 2026 10:00:00 GMT", "X-Custom", "data to carry out", "Te", "trailers", "Cache-Control", "max-age=0", "Host", "evil.example.com", "Forwarded", "for=x", "Via", "x", "Origin", "http://x",
	}
	allowed := map[string]bool{"Content-Type": true, "Content-Length": true, "Cache-Control": true, "Etag": true, "Vary": true, "Date": true, "X-Content-Type-Options": true, "Accept-Ranges": true, "Connection": true, "Content-Range": true, "Transfer-Encoding": true}
	for _, path := range []string{
		slowPath, "/maven/org/x/a/maven-metadata.xml", "/maven/org/x/a/maven-metadata.xml.sha1", "/go/example.com/a/@v/list", "/go/example.com/a/@v/v1.0.0.zip", "/npm/a", "/npm/a/-/a-1.0.0.tgz", "/pypi/simple/six/", "/pypi/files/six/six-1.whl",
		"/maven/org/x/b/1.0/b-1.0.jar", "/npm/none", "/pypi/simple/none/", "/go/none.example.com/@latest",
	} {
		for range 2 {
			a := g.get(path, sent...)
			for name, values := range a.header {
				if !allowed[name] || strings.Contains(strings.Join(values, " "), "theirs") || strings.Contains(strings.Join(values, " "), "evil") {
					t.Errorf("%s: %s: %v", path, name, values)
				}
			}
			if a.header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s: %v", path, a.header)
			}
		}
	}
	ours := map[string]bool{"Accept": true, "Accept-Encoding": true, "User-Agent": true, "If-None-Match": true, "If-Modified-Since": true}
	for _, req := range r.taken() {
		for name, values := range req.Header {
			if !ours[name] {
				t.Errorf("%s: %s: %v", req.URL, name, values)
			}
		}
		if req.Header.Get("User-Agent") != userAgent || !strings.HasPrefix(req.Host, "repo.test:") || req.ContentLength > 0 || strings.Contains(fmt.Sprint(req.Header), "bytes=") || req.Header.Get("If-None-Match") == "*" {
			t.Errorf("%s: %s %v", req.URL, req.Host, req.Header)
		}
	}
}

func TestEncodedFilesAreNotTaken(t *testing.T) {
	g := newRig(t)
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("%v", req.Header)
		}
		w.Header().Set("Content-Encoding", "gzip")
		fmt.Fprint(w, "\x1f\x8b")
	}})
	g.set(api.Maven, r.inside(""))
	g.refuse(slowPath, http.StatusBadGateway, "does not answer as one does")
}

func TestHostsOfAddresses(t *testing.T) {
	for text, want := range map[string][2]string{
		"https://Repo.Example.com/x":     {"repo.example.com:443", "repo.example.com"},
		"https://repo.example.com:443/x": {"repo.example.com:443", "repo.example.com"},
		"http://repo.example.com":        {"repo.example.com:80", "repo.example.com"},
		"http://repo.example.com:443":    {"repo.example.com:443", "repo.example.com:443"},
		"https://repo.example.com:8443":  {"repo.example.com:8443", "repo.example.com:8443"},
		"https://[FD00::1]/x":            {"[fd00::1]:443", "fd00::1"},
		"https://[fd00::1]:8443/x":       {"[fd00::1]:8443", "[fd00::1]:8443"},
	} {
		u, err := url.Parse(text)
		must(t, err)
		if hostPort(u) != want[0] || hostName(u) != want[1] {
			t.Errorf("%s: %s %s", text, hostPort(u), hostName(u))
		}
	}
}

// A tool asks for hundreds of things. If there is no connection, it shall not
// wait for one each time, and gets what is in the cache.
func TestNobodyWaitsForAConnectionAgainAndAgain(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.outage = time.Minute })
	r := newRepo(t, map[string]any{"/example.com/a/@v/list": "v1.0.0\n"})
	g.set(api.Go, r.inside(""))
	g.want("/go/example.com/a/@v/list", "v1.0.0\n")
	g.clock.advance(time.Hour)
	r.Close()
	dials := 0
	resolve := g.p.opts.resolve
	g.p.opts.resolve = func(ctx context.Context, host string) ([]netip.Addr, error) { dials++; return resolve(ctx, host) }
	g.set(api.Go, r.inside(""))
	for range 3 {
		g.want("/go/example.com/a/@v/list", "v1.0.0\n")
		g.lastProblem(api.ProblemStale)
		g.refuse("/go/example.com/b/@v/list", http.StatusBadGateway, "cannot be reached")
	}
	if dials != 2 {
		t.Errorf("%d connections were tried", dials)
	}
	// Other settings are another repository.
	again := newRepo(t, map[string]any{"/example.com/a/@v/list": "v1.0.1\n"})
	g.set(api.Go, again.inside(""))
	g.want("/go/example.com/a/@v/list", "v1.0.1\n")
}

// Nor for one that does not come about, which takes longest.
func TestNobodyWaitsForAConnectionThatDoesNotComeAbout(t *testing.T) {
	for _, err := range []error{&net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}, errors.New("net/http: TLS handshake timeout")} {
		g := newRig(t, func(o *Options) { o.limits.outage = time.Minute })
		r := newRepo(t, map[string]any{})
		g.set(api.Maven, r.inside(""))
		var dials atomic.Int32
		g.p.settings.upstream(api.Maven).client.DialContext = func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return nil, err
		}
		for range 3 {
			a := g.get(slowPath)
			if a.status < 500 {
				t.Errorf("%v: %d", err, a.status)
			}
		}
		if n := dials.Load(); n > 2 {
			t.Errorf("%v: %d connections were tried", err, n)
		}
	}
}

func TestAnOutageEnds(t *testing.T) {
	g := newRig(t)
	down := true
	r := newRepo(t, map[string]any{"/org/x/a/1.0/a-1.0.jar": "jar"})
	resolve := g.p.opts.resolve
	g.p.opts.resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
		if down {
			return nil, &net.DNSError{Err: "server failure", IsTemporary: true}
		}
		return resolve(ctx, host)
	}
	g.set(api.Maven, r.inside(""))
	g.refuse(slowPath, http.StatusBadGateway, "cannot be reached")
	down = false
	g.refuse(slowPath, http.StatusBadGateway, "cannot be reached")
	eventually(t, "it is asked again", func() bool { return g.get(slowPath).status == http.StatusOK })
	// Whoever gets an answer ends it for all.
	up := g.p.settings.upstream(api.Maven)
	r.put("/org/x/c/1.0/c-1.0.jar", func(w http.ResponseWriter, _ *http.Request) {
		up.outage.Store(&outage{until: time.Now().Add(time.Hour), fail: internalFailure()})
		fmt.Fprint(w, "jar")
	})
	g.want("/maven/org/x/c/1.0/c-1.0.jar", "jar")
	if up.outage.Load() != nil {
		t.Error("it goes on after an answer")
	}
	// An error of a repository that answers is none.
	r.put("/org/x/b/1.0/b-1.0.jar", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	g.refuse("/maven/org/x/b/1.0/b-1.0.jar", http.StatusBadGateway, "failed (503)")
	g.p.cache.mu.Lock()
	g.p.cache.removeLocked(entryName("maven/org/x/a/1.0/a-1.0.jar"))
	g.p.cache.mu.Unlock()
	g.want(slowPath, "jar")
}

// Nor does it wait for answers that do not come, again and again.
func TestNobodyWaitsForAnAnswerAgainAndAgain(t *testing.T) {
	g := newRig(t, func(o *Options) { o.limits.outage, o.limits.patience = time.Minute, time.Second })
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	silent := false
	serve := func(w http.ResponseWriter, r *http.Request) {
		if silent {
			select {
			case <-hang:
			case <-r.Context().Done():
			}
			return
		}
		fmt.Fprint(w, "v1.0.0\n")
	}
	r := newRepo(t, map[string]any{})
	for i := range 20 {
		r.put(fmt.Sprintf("/example.com/a%d/@v/list", i), serve)
	}
	g.set(api.Go, r.inside(""))
	for i := range 20 {
		g.want(fmt.Sprintf("/go/example.com/a%d/@v/list", i), "v1.0.0\n")
	}
	r.asked()
	g.clock.advance(time.Hour)
	silent = true
	started := time.Now()
	for i := range 20 {
		g.want(fmt.Sprintf("/go/example.com/a%d/@v/list", i), "v1.0.0\n")
	}
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("it took %v", took)
	}
	if n := len(r.asked()); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestAnOwnAddressIsNoRepository(t *testing.T) {
	own, err := net.InterfaceAddrs()
	must(t, err)
	for _, address := range own {
		prefix, err := netip.ParsePrefix(address.String())
		if err != nil {
			continue
		}
		d := dialer{private: true}
		if reason := d.refuse(prefix.Addr().Unmap().WithZone("")); reason == "" {
			t.Errorf("%s would be connected to", address)
		}
	}
}
