package webegress

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	api "github.com/yosukeno/pogo/webegress"
)

const testToken = "0123456789abcdef0123456789abcdef0123456789abcdef"

type admin struct {
	t       *testing.T
	handler http.Handler
}

func newAdmin(t *testing.T, g *Gateway) *admin {
	t.Helper()
	h, err := g.Admin(testToken)
	if err != nil {
		t.Fatal(err)
	}
	return &admin{t: t, handler: h}
}

func (a *admin) call(method, path, body string, out any) int {
	a.t.Helper()
	req := httptest.NewRequest(method, "http://egress"+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	a.handler.ServeHTTP(w, req)
	if out != nil && w.Code/100 == 2 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			a.t.Fatalf("%s %s: %v %q", method, path, err, w.Body.String())
		}
	}
	if w.Code/100 != 2 {
		var refusal struct{ Error adminError }
		if json.Unmarshal(w.Body.Bytes(), &refusal) != nil && w.Code != http.StatusMethodNotAllowed {
			a.t.Errorf("%s %s: a refusal that is not JSON: %q", method, path, w.Body.String())
		}
	}
	return w.Code
}

func serviceJSON(address, network, id string, generation int, policy string) string {
	data, _ := json.Marshal(api.Service{Address: address, Network: network, ServiceID: id, Generation: generation, Owner: "0f0f", Unit: "wu_one", Policy: policy})
	return string(data)
}

func TestTheTokenIsAskedFor(t *testing.T) {
	r := newRig(t, nil)
	if _, err := r.Admin("short"); err == nil {
		t.Error("a short token")
	}
	a := newAdmin(t, r.Gateway)
	for _, header := range []string{"", "Bearer wrong", "Bearer " + testToken + "x", testToken, "bearer " + testToken} {
		req := httptest.NewRequest("GET", "http://egress"+api.PathHealth, nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		w := httptest.NewRecorder()
		a.handler.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), CodePermissionDenied) {
			t.Errorf("%q: %d %s", header, w.Code, w.Body.String())
		}
	}
	var health api.Health
	if code := a.call("GET", api.PathHealth, "", &health); code != http.StatusOK {
		t.Fatal(code)
	}
	if health.Version != "v-test" || health.Services != 0 || health.Route != "172.30.0.1" || !health.StartedAt.Equal(r.started) {
		t.Errorf("%+v", health)
	}
	if code := a.call("GET", "/v1/nothing", "", nil); code != http.StatusNotFound {
		t.Error(code)
	}
	if code := a.call("POST", api.PathServices, "", nil); code != http.StatusMethodNotAllowed {
		t.Error(code)
	}
}

func TestServicesAreCheckedAndKept(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, func(o *Options) { o.StateDir = dir })
	a := newAdmin(t, r.Gateway)
	good := serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 3, "list api.example.com:443")
	for _, c := range []struct{ path, body string }{
		{"/10.213.0.11", good},
		{"/10.213.0.10", `{"address":"10.213.0.10"`},
		{"/10.213.0.10", strings.Replace(good, `"owner"`, `"unknown":1,"owner"`, 1)},
		{"/10.213.0.10", good + good},
		{"/10.213.0.10", `{"address":"10.213.0.10","network":"10.213.0.8/29","service_id":"` + strings.Repeat("x", 2<<20) + `"}`},
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.0/29", "svc_one", 3, "open")},     // not in its network
		{"/10.213.0.8", serviceJSON("10.213.0.8", "10.213.0.8/29", "svc_one", 3, "open")},       // the network's own
		{"/10.213.0.15", serviceJSON("10.213.0.15", "10.213.0.8/29", "svc_one", 3, "open")},     // its broadcast
		{"/10.214.0.10", serviceJSON("10.214.0.10", "10.214.0.8/29", "svc_one", 3, "open")},     // not in the pool
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.9/29", "svc_one", 3, "open")},     // not a network
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.0.0.0/8", "svc_one", 3, "open")},        // wider than the pool
		{"/::1", serviceJSON("::1", "10.213.0.8/29", "svc_one", 3, "open")},                     // IPv6
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "", 3, "open")},            // no ID
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc\none", 3, "open")},    // not plain
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", -1, "open")},    // generation
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 3, "")},         // no policy
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 3, "off")},      // not a policy
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 3, "list b a")}, // not in its usual form
		{"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 3, "list 127.0.0.1")},
	} {
		if code := a.call("PUT", api.PathServices+c.path, c.body, nil); code != http.StatusBadRequest {
			t.Errorf("%s %.80s: %d", c.path, c.body, code)
		}
	}
	if len(r.list()) != 0 {
		t.Fatal(r.list())
	}
	var stored api.Service
	if code := a.call("PUT", api.PathServices+"/10.213.0.10", good, &stored); code != http.StatusOK || stored.ServiceID != "svc_one" {
		t.Fatal(code, stored)
	}
	if code := a.call("PUT", api.PathServices+"/10.213.0.2", serviceJSON("10.213.0.2", "10.213.0.0/29", "svc_two", 1, "open"), nil); code != http.StatusOK {
		t.Fatal(code)
	}
	var list []api.Service
	if a.call("GET", api.PathServices, "", &list); len(list) != 2 || list[0].Address != "10.213.0.2" || list[1].Policy != "list api.example.com:443" {
		t.Fatalf("%+v", list)
	}
	if info, err := os.Stat(filepath.Join(dir, servicesFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
	// What it gave a generation stays with that generation.
	s := r.services[netip.MustParseAddr("10.213.0.10")]
	r.Gateway.mu.Lock()
	s.remember(netip.MustParseAddr("104.18.0.7"), "api.example.com", r.opts.now().Add(2*time.Hour), r.opts.now())
	r.answersChanged = true
	r.Gateway.mu.Unlock()
	if a.call("PUT", api.PathServices+"/10.213.0.10", good, nil); r.services[netip.MustParseAddr("10.213.0.10")] != s || s.count != 1 {
		t.Fatal("the same generation again lost what it had")
	}
	// After a start again, it has what it had.
	r.minute(r.opts.now())
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	again := newRig(t, func(o *Options) { o.StateDir = dir })
	if got := again.list(); len(got) != 2 || got[1] != list[1] {
		t.Fatalf("%+v", got)
	}
	back := again.services[netip.MustParseAddr("10.213.0.10")]
	if names := back.names(netip.MustParseAddr("104.18.0.7"), again.opts.now()); len(names) != 1 {
		t.Errorf("%v", names)
	}
	// Another generation at the address has nothing of the old one's.
	a = newAdmin(t, again.Gateway)
	a.call("PUT", api.PathServices+"/10.213.0.10", serviceJSON("10.213.0.10", "10.213.0.8/29", "svc_one", 4, "list api.example.com:443"), nil)
	if s := again.services[netip.MustParseAddr("10.213.0.10")]; s == back || s.count != 0 || !back.gone {
		t.Error("another generation took over what the old one had")
	}
	// Deleted is deleted, also twice, and kept so.
	for range 2 {
		if code := a.call("DELETE", api.PathServices+"/10.213.0.10", "", nil); code != http.StatusNoContent {
			t.Fatal(code)
		}
	}
	if code := a.call("DELETE", api.PathServices+"/10.213.0.010", "", nil); code != http.StatusBadRequest {
		t.Error(code)
	}
	again.Close()
	data, _ := os.ReadFile(filepath.Join(dir, servicesFile))
	if strings.Contains(string(data), "svc_one") || !strings.Contains(string(data), "svc_two") {
		t.Errorf("%s", data)
	}
	// A file it cannot read costs the services, not the start.
	os.WriteFile(filepath.Join(dir, servicesFile), []byte("{"), 0o600)
	if r := newRig(t, func(o *Options) { o.StateDir = dir }); len(r.list()) != 0 || !strings.Contains(r.logged.String(), "cannot be read") {
		t.Error(r.list(), r.logged.String())
	}
}

func TestOneGatewayAtATime(t *testing.T) {
	dir := t.TempDir()
	newRig(t, func(o *Options) { o.StateDir = dir })
	_, err := New(Options{StateDir: dir, Pool: testPool, Upstream: netip.MustParseAddrPort("127.0.0.1:53")})
	if err == nil || !strings.Contains(err.Error(), "another gateway has it") {
		t.Error(err)
	}
	for _, o := range []Options{
		{StateDir: "relative", Pool: testPool, Upstream: netip.MustParseAddrPort("127.0.0.1:53")},
		{StateDir: dir, Pool: netip.MustParsePrefix("8.8.0.0/16"), Upstream: netip.MustParseAddrPort("127.0.0.1:53")},
		{StateDir: dir, Pool: testPool},
		{StateDir: dir, Pool: testPool, Upstream: netip.MustParseAddrPort("127.0.0.1:53"), Forbid: []netip.Prefix{netip.MustParsePrefix("10.0.0.1/8")}},
		{StateDir: dir, Pool: testPool, Upstream: netip.MustParseAddrPort("127.0.0.1:53"), MaxConnections: -1},
	} {
		if _, err := New(o); err == nil {
			t.Errorf("%+v", o)
		}
	}
}

func TestTheLogPage(t *testing.T) {
	r := newRig(t, nil)
	a := newAdmin(t, r.Gateway)
	for _, query := range []string{"", "?service=", "?service=svc_one&limit=0", "?service=svc_one&limit=x", "?service=svc%0Aone"} {
		if code := a.call("GET", api.PathLog+query, "", nil); code != http.StatusBadRequest {
			t.Errorf("%q: %d", query, code)
		}
	}
	var page api.LogPage
	if a.call("GET", api.PathLog+"?service=svc_one", "", &page); page.Entries == nil || len(page.Entries) != 0 || page.Summary.Since.IsZero() {
		t.Errorf("%+v", page)
	}
	// Written now: there at once, before its minute is written.
	k := entryKey{service: "svc_one", generation: 1, kind: api.KindTCP, address: "1.1.1.1", port: 443, allowed: false, reason: api.ReasonNotListed}
	for i := range 600 {
		k.port = 1 + i
		r.log.add(k, r.opts.now())
	}
	if a.call("GET", api.PathLog+"?service=svc_one", "", &page); len(page.Entries) != defaultLogLimit || page.Summary.Denied != 600 {
		t.Errorf("%d %+v", len(page.Entries), page.Summary)
	}
	if a.call("GET", api.PathLog+"?service=svc_one&limit=5000", "", &page); len(page.Entries) != maxLogLimit {
		t.Errorf("%d", len(page.Entries))
	}
	if a.call("GET", api.PathLog+"?service=svc_two&limit=3", "", &page); len(page.Entries) != 0 {
		t.Errorf("%d", len(page.Entries))
	}
}

func TestTokenFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token")
	token, err := ReadOrCreateToken(file)
	if err != nil || len(token) != 64 {
		t.Fatal(token, err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("%v %v", info.Mode(), err)
	}
	if again, err := ReadOrCreateToken(file); err != nil || again != token {
		t.Error(again, err)
	}
	// Narrower is as good, and left as it is.
	os.Chmod(file, 0o600)
	if again, err := ReadOrCreateToken(file); err != nil || again != token {
		t.Error(again, err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Error(info.Mode())
	}
	for _, mode := range []os.FileMode{0o644, 0o660, 0o642, 0o666, 0o604, 0o641} {
		os.Chmod(file, mode)
		if _, err := ReadOrCreateToken(file); err == nil || !strings.Contains(err.Error(), "0640 or 0600") {
			t.Errorf("%04o: %v", mode, err)
		}
	}
	os.Chmod(file, 0o600)
	os.WriteFile(file, []byte("short\n"), 0o600)
	if _, err := ReadOrCreateToken(file); err == nil {
		t.Error("a short token")
	}
	if _, err := ReadOrCreateToken(filepath.Join(dir, "none", "token")); err == nil {
		t.Error("in a directory that is not there")
	}
	if _, err := ReadOrCreateToken(dir); err == nil {
		t.Error("a directory")
	}
	data, _ := io.ReadAll(strings.NewReader(token))
	if strings.ContainsAny(string(data), " \n") {
		t.Error(token)
	}
}
