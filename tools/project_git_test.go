package tools

import (
	"context"
	"testing"
)

func TestProjectGitRegistryRequiresWritableHostBackend(t *testing.T) {
	backend := func(context.Context, ProjectGitRequest) (Result, error) { return Result{}, nil }
	for _, opts := range []Options{{}, {ProjectGit: backend, ReadOnly: true}, {ProjectGit: backend, Scope: NoCommandScope()}} {
		opts.Cwd = t.TempDir()
		opts.Synth = []Tool{nameStub{name: ProjectGitName}}
		opts.MCP = []Tool{&MCPTool{wireName: ProjectGitName}}
		first := New(opts)
		bash := []string{"bash"}
		synced, _, err := first.WithNativeSelection(&bash, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []*Registry{first, synced, synced.WithMCP(opts.MCP)} {
			if _, ok := r.Get(ProjectGitName); ok {
				t.Fatal("selection or external declaration manufactured project Git")
			}
		}
	}
}
