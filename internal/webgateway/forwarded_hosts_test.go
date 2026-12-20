package webgateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// People who cannot reach the gateway's machine open the site at another
// machine's port that forwards to it (an SSH or TCP forward). The browser keeps
// that machine's address and port in Host, so the gateway takes that exact pair
// as one of its main addresses, and the canonical one when everyone comes that way.
func forwardedRouter(t *testing.T) (*routerFixture, string) {
	t.Helper()
	var port string
	main := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host+"|"+r.Header.Get("X-Forwarded-Host"))
	})
	f := testRouter(t, nil, main, func(options *RouterOptions) {
		original, _ := url.Parse(options.PublicOrigin)
		port = original.Port()
		options.PublicOrigin = "http://10.9.8.53:8079"
		options.PreviewMode, options.PreviewDomain = "path", ""
		options.MainHosts = []string{"192.168.75.241:" + port, "localhost:" + port, "127.0.0.1:" + port, "10.9.8.53:8079", "10.9.8.54:8080"}
	}, false)
	f.public = f.router.origin.String()
	return f, port
}

func TestAForwardedAddressReachesTheMainSiteWithItsOwnPort(t *testing.T) {
	f, port := forwardedRouter(t)
	for _, authority := range []string{"10.9.8.53:8079", "10.9.8.54:8080", "192.168.75.241:" + port, "localhost:" + port} {
		resp, body := response(t, f.client, http.MethodGet, "http://"+authority+"/", nil, nil)
		if resp.StatusCode != http.StatusOK || body != authority+"|"+authority {
			t.Fatalf("main address %s: %d %q", authority, resp.StatusCode, body)
		}
	}
	// Only the configured pairs: another port of the forwarding machine, the
	// forward's port on this machine's address, or an unknown machine on it.
	for _, authority := range []string{"10.9.8.53:8080", "10.9.8.54:8079", "10.9.8.53:" + port, "192.168.75.241:8079", "10.9.8.55:8079", "10.9.8.53:08079"} {
		resp, body := response(t, f.client, http.MethodGet, "http://"+authority+"/", nil, nil)
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, "|") {
			t.Fatalf("unconfigured address %s reached the main site: %d %q", authority, resp.StatusCode, body)
		}
	}
}

func TestWebsitesOfAForwardedSiteFollowTheAddressTheyAreOpenedAt(t *testing.T) {
	f, port := forwardedRouter(t)
	grant := applyOpen(t, f, f.record())
	if f.public != "http://10.9.8.53:8079" || grant.CanonicalOrigin != f.public || !strings.HasPrefix(grant.PreviewURL, f.public+previewPathPrefix) {
		t.Fatalf("the forwarded address is not the canonical one: %s %s", grant.CanonicalOrigin, grant.PreviewURL)
	}
	parents := []string{"http://10.9.8.53:8079", "http://10.9.8.54:8080", "http://127.0.0.1:" + port, "http://192.168.75.241:" + port, "http://localhost:" + port}
	sort.Strings(parents)
	if !reflect.DeepEqual(grant.AllowedParentOrigins, parents) {
		t.Fatalf("parent origins: %v", grant.AllowedParentOrigins)
	}
	for _, authority := range []string{"10.9.8.53:8079", "10.9.8.54:8080", "192.168.75.241:" + port} {
		u, _ := url.Parse(grant.PreviewURL)
		u.Host = authority
		resp, _ := response(t, f.client, http.MethodGet, u.String(), nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("website at %s: %d", authority, resp.StatusCode)
		}
		policy := resp.Header.Get("Content-Security-Policy")
		if got := cspDirective(policy, "frame-ancestors"); !reflect.DeepEqual(got, parents) {
			t.Fatalf("frame-ancestors at %s: %v", authority, got)
		}
		if got := cspDirective(policy, "connect-src"); !reflect.DeepEqual(got, []string{u.String(), strings.Replace(u.String(), "http://", "ws://", 1)}) {
			t.Fatalf("connect-src at %s: %v", authority, got)
		}
	}
	u, _ := url.Parse(grant.PreviewURL)
	u.Host = "10.9.8.53:8080"
	if resp, _ := response(t, f.client, http.MethodGet, u.String(), nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatal("a website was served at an unconfigured port of the forwarding machine")
	}
}

func TestForwardedMainAddressConfiguration(t *testing.T) {
	router, err := NewRouter(RouterOptions{MainUpstream: "http://pogo:7777", PublicOrigin: "http://10.9.8.53:8079", MainHosts: []string{"10.9.8.53:8079", "192.168.1.10:19770", "localhost:19770"}, PreviewMode: "path", AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"http://10.9.8.53:8079", "http://192.168.1.10:19770", "http://localhost:19770"}; !reflect.DeepEqual(router.parentOrigins, want) {
		t.Fatalf("parent origins: %v", router.parentOrigins)
	}
	router.Close()
	for _, hosts := range [][]string{
		{"10.9.8.53:8079", "localhost:0"},
		{"10.9.8.53:8079", "localhost:65536"},
		{"10.9.8.53:8079", "localhost:08079"},
		{"10.9.8.53:8079", "localhost:port"},
		{"localhost:19770"}, // the canonical address must still be one of them
	} {
		if router, err := NewRouter(RouterOptions{MainUpstream: "http://pogo:7777", PublicOrigin: "http://10.9.8.53:8079", MainHosts: hosts, PreviewMode: "path", AllowInsecureHTTP: true}); err == nil {
			router.Close()
			t.Fatalf("accepted main addresses %v", hosts)
		}
	}
	// A separate website port keeps its own: a main address on another port is
	// not a website address.
	router, err = NewRouter(RouterOptions{MainUpstream: "http://pogo:7777", PublicOrigin: "http://localhost:19770", MainHosts: []string{"localhost:19770", "localhost:8079"}, PreviewOrigin: "http://localhost:19771", PreviewMode: "path", AllowInsecureHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer router.Close()
	for _, host := range []string{"localhost:8079", "localhost:19770"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+previewPathPrefix+strings.Repeat("a", 48)+"/", nil)
		router.PreviewHandler().ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("website port answered for main address %s: %d", host, w.Code)
		}
	}
}
