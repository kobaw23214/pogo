package tools

import "testing"

func TestRetiredBackgroundToolsCannotReturnOnRegistryRefresh(t *testing.T) {
	names := LegacyBackgroundPermissions()
	mcp := []Tool{}
	synth := []Tool{}
	for _, name := range names {
		mcp = append(mcp, &MCPTool{wireName: name})
		synth = append(synth, nameStub{name: name})
	}
	r := New(Options{Cwd: t.TempDir(), Enabled: &names, Watches: &fakeWatchBackend{}, Synth: synth, MCP: mcp})
	check := func(r *Registry) {
		t.Helper()
		for _, name := range names {
			if _, ok := r.HostNativeTool(name); ok {
				t.Fatalf("created a host template for retired tool %s", name)
			}
			if _, ok := r.Get(name); ok {
				t.Fatalf("exposed retired tool %s", name)
			}
		}
		if _, ok := r.Get("bash"); ok {
			t.Fatal("legacy grants enabled shell execution")
		}
	}
	check(r)
	check(r.WithMCP(mcp))
	r, apply, err := r.WithSkillContext(SkillContextUpdate{Tools: synth})
	if err != nil {
		t.Fatal(err)
	}
	apply()
	check(r)
	r, apply, err = r.WithNativeSelection(&names, nil)
	if err != nil {
		t.Fatal(err)
	}
	apply()
	check(r)
}
