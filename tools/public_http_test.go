package tools

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// PublicHTTP is web_fetch's way to a public address, shared with the
// notification webhook (parity list #2): what it refuses, what it does not
// follow, and what its errors leave out.

func TestPublicHTTPRefusesAnAddressThatIsNotPublicBeforeAnyRequest(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	for _, name := range []string{"127.0.0.1", "10.0.0.7", "169.254.169.254", "[::1]", "metadata.internal"} {
		resolve := func(_ context.Context, host string) ([]net.IP, error) {
			if host == "metadata.internal" {
				return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("192.168.1.9")}, nil // one public, one not: refused
			}
			return []net.IP{net.ParseIP(strings.Trim(host, "[]"))}, nil
		}
		req, _ := http.NewRequest(http.MethodPost, "https://"+name+"/hook?key=SECRET", strings.NewReader("{}"))
		_, err := PublicHTTP{Resolve: resolve, Refusal: "only public addresses"}.Do(context.Background(), req)
		var refused *NotPublicError
		if !errors.As(err, &refused) {
			t.Fatalf("%s: want a refusal, got %v", name, err)
		}
		if strings.Contains(err.Error(), "SECRET") || !strings.HasSuffix(err.Error(), "only public addresses") {
			t.Fatalf("%s: the refusal says %q", name, err)
		}
	}
	if hit {
		t.Fatal("a refused address was reached")
	}
}

func TestPublicHTTPPostsToAnAllowedAddressAndFollowsNoRedirect(t *testing.T) {
	var got struct{ method, body, ua string }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/hook", http.StatusFound)
			return
		}
		b, _ := io.ReadAll(r.Body)
		got.method, got.body, got.ua = r.Method, string(b), r.Header.Get("User-Agent")
		_, _ = io.WriteString(w, `{"errcode":0}`)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	p := PublicHTTP{AllowAddr: func(ip net.IP, _ int) bool { return ip.IsLoopback() }, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}

	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/hook", strings.NewReader(`{"a":1}`))
	req.Header.Set("User-Agent", "pogo-notify")
	resp, err := p.Do(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || got.method != http.MethodPost || got.body != `{"a":1}` || got.ua != "pogo-notify" {
		t.Fatalf("status %d, the server got %+v", resp.StatusCode, got)
	}

	moved, _ := http.NewRequest(http.MethodPost, "http://"+u.Host+"/moved", strings.NewReader(`{}`))
	resp, err = p.Do(context.Background(), moved)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("a redirect was followed: status %d", resp.StatusCode)
	}
}

func TestPublicHTTPErrorsLeaveTheAddressOut(t *testing.T) {
	// Nothing listens there: the connection fails. Go's own error for that
	// prints the whole address, query and all; a webhook's token is in it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/cgi-bin/webhook/send?key=SECRET-KEY", strings.NewReader("{}"))
	_, err = PublicHTTP{AllowAddr: func(net.IP, int) bool { return true }, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}.Do(context.Background(), req)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "SECRET-KEY") || strings.Contains(err.Error(), "/cgi-bin/") {
		t.Fatalf("the error carries the address: %q", err)
	}
}
