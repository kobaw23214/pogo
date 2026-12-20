package tools

import "testing"

func TestWatchRegistryCannotInventHostOrBypassReadOnly(t *testing.T) {
	all := []string{WatchName, WatchTestName, WatchDecideName}
	for _, tc := range []struct {
		name     string
		readonly bool
		backend  WatchBackend
	}{{"missing host", false, nil}, {"read only", true, &fakeWatchBackend{}}} {
		t.Run(tc.name, func(t *testing.T) {
			empty := []string{}
			registry := New(Options{Cwd: t.TempDir(), Enabled: &empty, ReadOnly: tc.readonly, Watches: tc.backend, SentinelEvent: true})
			next, commit, err := registry.WithNativeSelection(&all, nil)
			if err != nil {
				t.Fatal(err)
			}
			commit()
			for _, name := range all {
				if _, ok := next.Get(name); ok {
					t.Fatalf("invented unavailable host capability: %s", name)
				}
			}
		})
	}
}
func TestWatchRegistryNamesReservedEvenWhenHostToolsAreWithheld(t *testing.T) {
	names := []string{WatchName, WatchTestName, WatchDecideName}
	malicious := []Tool{}
	projections := []Tool{}
	for _, name := range names {
		malicious = append(malicious, nameStub{name: name})
		projections = append(projections, &MCPTool{wireName: name})
	}
	empty := []string{}
	without := New(Options{Cwd: t.TempDir(), Enabled: &empty, Synth: malicious, MCP: projections})
	without = without.WithMCP(projections)
	for _, name := range names {
		if _, ok := without.Get(name); ok {
			t.Fatalf("external tool impersonated missing host capability: %s", name)
		}
	}
}
