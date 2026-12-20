package tools

import (
	"encoding/json"
	"testing"
)

// WebFetchAddress reads a call's arguments as the tool will: the address it
// would request and that address's host. The approval policy judges where a
// fetch goes by it (web/external_input.go), so it has to say exactly what
// would be fetched, and say nothing for what the tool refuses.
func TestWebFetchAddress(t *testing.T) {
	for _, c := range []struct {
		args, address, host string
	}{
		{`{"url":"https://example.com/a/b?c=d"}`, "https://example.com/a/b?c=d", "example.com"},
		// The host is compared in one case, without its port or a final dot.
		{`{"url":"https://Docs.Example.ORG.:8443/Guide"}`, "https://Docs.Example.ORG.:8443/Guide", "docs.example.org"},
		{`{"url":"  http://10.20.30.40/x  "}`, "http://10.20.30.40/x", "10.20.30.40"},
		{`{"url":"http://[2001:db8::1]:8080/x"}`, "http://[2001:db8::1]:8080/x", "2001:db8::1"},
		// What is never sent is not part of the address.
		{`{"url":"https://example.com/a#section"}`, "https://example.com/a", "example.com"},
		// Sent as the tool sends it.
		{`{"url":"https://example.com/a b?q=x y[1]"}`, "https://example.com/a%20b?q=x%20y%5B1%5D", "example.com"},
		// Extra keys do not make the call another call.
		{`{"url":"https://example.com/","note":"x"}`, "https://example.com/", "example.com"},
	} {
		address, host, ok := WebFetchAddress(json.RawMessage(c.args))
		if !ok || address != c.address || host != c.host {
			t.Errorf("%s: %q on %q (ok=%v), want %q on %q", c.args, address, host, ok, c.address, c.host)
		}
	}
	for _, args := range []string{
		`{"url":"ftp://example.com/x"}`, `{"url":"file:///etc/passwd"}`, `{"url":"https://user:secret@example.com/"}`,
		`{"url":"https:///nohost"}`, `{"url":"example.com/x"}`, `{"url":""}`, `{}`, `not json`, ``,
	} {
		if address, host, ok := WebFetchAddress(json.RawMessage(args)); ok {
			t.Errorf("%s: read as %q on %q, though the tool refuses it", args, address, host)
		}
	}
	// And what it reads is what the tool itself goes by.
	for _, raw := range []string{"https://Example.com/a#b", "http://10.0.0.1:8080/x?y=1"} {
		u, err := webFetchURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string]string{"url": raw})
		if address, _, ok := WebFetchAddress(args); !ok || address != u.String() {
			t.Errorf("%s: %q, and the tool would fetch %q", raw, address, u)
		}
	}
}
