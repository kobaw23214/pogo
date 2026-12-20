package agent

import (
	"context"
	"fmt"

	"github.com/yosukeno/pogo/tools"
)

// ReplaceMCP replaces only the external tools and rebuilds their model
// declarations from the very same registry. Like SetClient, the owning driver
// must serialize this with RunMessage and compaction; an active loop refuses
// the change. History, usage, citations and stateful built-ins are preserved.
//
// The layered-discovery selection set resets with the snapshot: names chosen
// against the old definitions are never implicitly retained against new ones.
// The view itself is rebuilt by rebuildMCPView, which also re-estimates the
// fixed cost and invalidates the provider measurement whenever the visible
// definitions change — even when the byte total happens to stay identical.
func (a *Agent) ReplaceMCP(projected []tools.Tool) error {
	return a.ReplaceMCPWithCommit(projected, nil)
}

type mcpRefreshKey struct{ owner *Agent }

// WithMCPRefresh lets a host reconcile its local grants on the loop goroutine.
// The callback runs before model requests and before reviewing fresh calls,
// never during execution. It must call apply synchronously, under the same
// host lock used to replace the approval policy. A child Agent inheriting the
// context cannot consume its parent's refresh.
func (a *Agent) WithMCPRefresh(ctx context.Context, refresh func(apply func([]tools.Tool))) context.Context {
	return context.WithValue(ctx, mcpRefreshKey{a}, refresh)
}

func (a *Agent) refreshRunMCP(ctx context.Context) {
	refresh, _ := ctx.Value(mcpRefreshKey{a}).(func(func([]tools.Tool)))
	if refresh == nil || ctx.Err() != nil {
		return
	}
	refresh(func(projected []tools.Tool) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.registry = a.registry.WithMCP(projected)
		// Keep pending describe results from earlier calls in this batch.
		// applyPendingSelections rechecks their fingerprints when it settles.
		a.mcpSelected = a.historyMCPSelection()
		a.rebuildMCPView()
	})
}

// ReplaceMCPWithCommit persists an idle host policy before replacing its live
// registry. A failed commit leaves tool definitions and discovery untouched.
func (a *Agent) ReplaceMCPWithCommit(projected []tools.Tool, persist func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.running {
		return fmt.Errorf("cannot replace MCP tools during an active run")
	}
	if persist != nil {
		if err := persist(); err != nil {
			return err
		}
	}
	a.registry = a.registry.WithMCP(projected)
	a.resetMCPSelection()
	return nil
}
