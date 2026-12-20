package addrscan

import "testing"

// Host is what the fetch table judges "is this somewhere else" by
// (tools/command_fetch.go): the host alone, whatever the address carried
// around it.
func TestHostOfAnAddress(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"https://Example.com:8443/a/b?c=d", "example.com"},
		{"http://localhost:3000/health", "localhost"},
		{"localhost:3000", "localhost"},
		{"127.0.0.1:8080/x", "127.0.0.1"},
		{"http://[::1]:9000/", "::1"},
		{"[::1]:9000", "::1"},
		{"::1", "::1"},
		{"docs.example.org/guide", "docs.example.org"},
		{"someone@mail.example.net", "mail.example.net"},
		{"ftp://files.example.com/pub", "files.example.com"},
		{"https://user@host.example.com/x", "host.example.com"},
	} {
		found := Scan(c.text)
		if len(found) != 1 {
			t.Errorf("%q: found %d things, want one: %+v", c.text, len(found), found)
			continue
		}
		if got := found[0].Host(); got != c.want {
			t.Errorf("%q: host %q, want %q", c.text, got, c.want)
		}
	}
	// A token goes nowhere.
	for _, f := range Scan("ghp_" + "ExampleA1" + "ExampleB2" + "ExampleC3" + "ExampleD4") {
		if f.Kind == Token && f.Host() != "" {
			t.Errorf("a token has host %q", f.Host())
		}
	}
}
