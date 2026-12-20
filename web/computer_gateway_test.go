package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cu "github.com/yosukeno/pogo/computeruse"
	"github.com/yosukeno/pogo/internal/webgateway"
)

const (
	computerTestPeer  = "172.29.0.2"
	computerTestHosts = "192.168.75.249:19770,localhost:19770,127.0.0.1:19770"
)

func computerGatewayServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{mgr: &Manager{cfg: Config{Computers: &cu.Service{}}}, opts: ServerOptions{Token: "fixture"}}
	if err := s.opts.ConfigureComputerGateway(computerTestPeer, computerTestHosts); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestComputerGatewayConfig(t *testing.T) {
	for _, c := range []struct{ peer, hosts string }{
		{"", computerTestHosts},
		{computerTestPeer, ""},
		{"127.0.0.1", computerTestHosts},
		{"172.29.0.0/16", computerTestHosts},
		{"203.0.113.1", computerTestHosts},
		{computerTestPeer, "203.0.113.11:19770"},
		{computerTestPeer, "pogo.example.test:19770"},
		{computerTestPeer, "localhost:19770,localhost:0"},
		{computerTestPeer, "localhost:65536"},
		{computerTestPeer, "http://localhost:19770"},
		{computerTestPeer, "localhost:19770/"},
		{computerTestPeer, "*:19770"},
	} {
		s := computerGatewayServer(t)
		if s.opts.ConfigureComputerGateway(c.peer, c.hosts) == nil || s.opts.ComputerGatewayPeer != "" || len(s.opts.ComputerGatewayHosts) != 0 {
			t.Errorf("expected disabled gateway for %+v", c)
		}
	}
}

func TestComputerGatewayRequest(t *testing.T) {
	s := computerGatewayServer(t)
	for _, host := range strings.Split(computerTestHosts, ",") {
		fresh := func() *http.Request {
			r := httptest.NewRequest("GET", "http://"+host+"/api/computers", nil)
			r.RemoteAddr = computerTestPeer + ":39985"
			r.Header.Set("X-Forwarded-Host", host)
			r.Header.Set("X-Forwarded-Proto", "http")
			r.Header.Set("X-Forwarded-For", "172.28.0.1")
			return r
		}
		if !s.computersEnabled(fresh()) {
			t.Fatalf("origin-less API read through %s disabled", host)
		}
		r := fresh()
		r.Method = "POST"
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Origin", "http://"+host)
		r.Header.Set("Referer", "http://"+host+"/manage/computers")
		if !s.computersEnabled(r) {
			t.Fatal("same-origin write blocked")
		}
		unauthenticated := s.opts
		unauthenticated.Token = ""
		if (&Server{mgr: s.mgr, opts: unauthenticated}).computersEnabled(r) {
			t.Fatal("proxy settings cannot replace application authentication")
		}
		for _, authority := range []string{"localhost:19771", "192.168.75.100:19770", "public.invalid:19770"} {
			out := fresh()
			out.Host = authority
			out.Header.Set("X-Forwarded-Host", authority)
			if s.computersEnabled(out) {
				t.Errorf("unlisted host %s", authority)
			}
		}
		for _, addr := range []string{"127.0.0.1", "192.168.75.10", "172.29.0.5", ""} {
			r := fresh()
			r.RemoteAddr = addr + ":49823"
			if s.computersEnabled(r) {
				t.Errorf("trusted forwarding headers from %q", addr)
			}
		}
		for key, values := range map[string][]string{
			"Origin":            {"https://" + host, "http://" + host + "/", "null", "http://localhost:19771", ""},
			"Referer":           {"http://127.0.0.1:19771/", "https://" + host + "/", "http://user@" + host, "//" + host},
			"Sec-Fetch-Site":    {"same-site", "cross-site"},
			"X-Forwarded-Proto": {"https", ""},
			"X-Forwarded-Host":  {"localhost:8080", ""},
			"X-Forwarded-For":   {"203.0.113.1", "", "127.0.0.1, 192.168.1.1", "127.0.0.1:2039", "169.254.1.2", "0.0.0.0"},
			"X-Forwarded-Port":  {"19770"},
			"X-Real-Ip":         {"127.0.0.1"},
			"Forwarded":         {"proto=http"},
		} {
			for _, value := range values {
				r := fresh()
				r.Header.Set(key, value)
				if s.computersEnabled(r) {
					t.Errorf("%s admitted %s=%q", host, key, value)
				}
			}
		}
		for _, key := range []string{"X-Forwarded-Host", "X-Forwarded-For", "X-Forwarded-Proto", "Origin", "Referer", "Sec-Fetch-Site"} {
			out := r.Clone(t.Context())
			out.Header.Add(key, r.Header.Get(key))
			if s.computersEnabled(out) {
				t.Errorf("duplicate %s", key)
			}
			if strings.HasPrefix(key, "X-Forwarded-") {
				out.Header.Del(key)
				if s.computersEnabled(out) {
					t.Errorf("missing %s", key)
				}
			}
		}
	}
}

// Exercise the real Pogo router and Go ReverseProxy. This also pins the
// expected X-Forwarded-For format (one bare IP, without the TCP port).
func TestComputerGatewayRouter(t *testing.T) {
	s := computerGatewayServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Forwarded-For") != "172.28.0.1" {
			t.Errorf("unexpected hop: %q", r.Header.Get("X-Forwarded-For"))
		}
		// Simulate the fixed private peer on the loopback test listener.
		r.RemoteAddr = computerTestPeer + ":35381"
		if !s.computersEnabled(r) {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(200)
	}))
	defer upstream.Close()
	router, err := webgateway.NewRouter(webgateway.RouterOptions{
		MainUpstream: upstream.URL, MainHosts: strings.Split(computerTestHosts, ","),
		PublicOrigin: "http://192.168.75.249:19770", PreviewMode: "path",
		AllowInsecureHTTP: true, AllowLoopbackUpstream: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer router.Close()
	for _, host := range strings.Split(computerTestHosts, ",") {
		r := httptest.NewRequest("GET", "http://"+host+"/api/computers", nil)
		r.RemoteAddr = "172.28.0.1:56789"
		r.Header.Set("X-Forwarded-Host", "invalid")
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "192.0.2.17")
		r.Header.Set("Forwarded", "for=192.0.2.17")
		r.Header.Set("X-Real-IP", "192.0.2.17")
		w := httptest.NewRecorder()
		router.Handler().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("host=%q status=%d want=200", host, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://localhost:19770/api/computers", nil)
	r.RemoteAddr = computerTestPeer + ":34234"
	r.Header.Set("X-Forwarded-Host", r.Host)
	r.Header.Set("X-Forwarded-Proto", "http")
	r.Header.Set("X-Forwarded-For", "172.28.0.1")
	if err := s.opts.ConfigureComputerGateway("", ""); err != nil || s.computersEnabled(r) {
		t.Fatal("gateway not disabled by default")
	}
}
