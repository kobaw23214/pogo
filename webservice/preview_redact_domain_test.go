package webservice

import (
	"strings"
	"testing"
)

// In domain mode the bearer capability is a website's host: its first label
// under the preview domain. A public share must not carry it in any spelling
// an answer or a tool result writes it in, as path mode's already does not.
func TestDomainPreviewHostsAreRedactedInEverySpelling(t *testing.T) {
	m := &Manager{}
	m.disk.PreviewDomains = []string{"preview.example.com"}
	token := "0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, text := range []string{
		"open https://" + token + ".preview.example.com/ now",
		"deployed at " + token + ".preview.example.com, have a look",
		"deployed at " + strings.ToUpper(token) + ".Preview.Example.com/app?x=1",
		`{"preview_url":"https:\/\/` + token + `.preview.example.com\/"}`,
		"(" + token[:12] + ".preview.example.com)",
		"at " + token + ".preview.example.com:8443/x",
	} {
		got := m.RedactPreviewURLs(text)
		if strings.Contains(strings.ToLower(got), token[:12]) {
			t.Errorf("%q\n  kept the capability: %q", text, got)
		}
	}
	// What is not a preview host stays as written.
	for _, text := range []string{
		"see https://docs.example.com/guide and example.com",
		"the domain preview.example.com itself",
		"a deeper name x." + token + ".preview.example.com is not a website",
		"email someone@preview.example.com",
	} {
		if got := m.RedactPreviewURLs(text); got != text {
			t.Errorf("%q was changed to %q", text, got)
		}
	}
}
