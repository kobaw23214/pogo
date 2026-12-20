package webservice

import (
	"context"
	"slices"
	"testing"
)

// The gateway's word on where the native browser reaches it is passed on as a
// bare origin, and only where workspace previews are there to be reached.
func TestCapabilitiesPassOnTheVerifiedBrowserOrigin(t *testing.T) {
	m, _, runner, gw := previewFixture(t)
	ctx := context.Background()
	if got := m.Capabilities().BrowserOrigin; got != "" {
		t.Fatalf("an unverified route was told: %q", got)
	}
	for _, tc := range []struct{ told, want string }{
		{"http://192.168.1.10:19770", "http://192.168.1.10:19770"},
		{"https://pogo.example.test", "https://pogo.example.test"},
		{"http://192.168.1.10:19770/", ""},
		{"http://192.168.1.10:19770/_pogo/workspace/", ""},
		{"http://192.168.1.10:19770?x=1", ""},
		{"http://user:pw@192.168.1.10:19770", ""},
		{"ftp://192.168.1.10", ""},
		{"192.168.1.10:19770", ""},
	} {
		gw.set(func(g *capabilityGateway) { g.caps.BrowserOrigin = tc.told })
		if err := m.Preflight(ctx); err != nil {
			t.Fatal(err)
		}
		if got := m.Capabilities().BrowserOrigin; got != tc.want {
			t.Fatalf("told %q: got %q, want %q", tc.told, got, tc.want)
		}
	}
	gw.set(func(g *capabilityGateway) { g.caps.BrowserOrigin = "http://192.168.1.10:19770" })
	runner.set(func(r *capabilityRunner) {
		r.caps.Features = slices.DeleteFunc(r.caps.Features, func(f string) bool { return f == FeatureWorkspacePreview })
	})
	if err := m.Preflight(ctx); err != nil {
		t.Fatal(err)
	}
	if got := m.Capabilities().BrowserOrigin; got != "" {
		t.Fatalf("an origin without workspace previews: %q", got)
	}
}
