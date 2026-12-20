package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// A sandbox mode saved in the settings dialog is restored before anything in
// the server's start-up reads the sandbox policy.
//
// The first read is where the start-up lines about containment are written,
// once: "sandbox off (runtime override…)" when the saved mode took the sandbox
// away, and "NO ISOLATION between conversations' commands" on a host with
// several accounts. Building the Manager reads the policy (it reports how
// conversations' commands are kept apart), so a restore that came after it
// left both lines unwritten: an instance whose operator once switched the
// sandbox off in the settings started with POGO_SANDBOX=enforce in its
// environment, no boundary at all, and nothing at start-up to say so but the
// one line that the override was restored.
//
// What the lines say is only observable on Linux with a sandbox to probe, so
// the order is held here, in the source: within serveWeb, the call that
// restores the override stands before the call that builds the Manager.
func TestSavedSandboxModeIsRestoredBeforeTheManagerIsBuilt(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "serve.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var serve *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "serveWeb" {
			serve = fn
		}
	}
	if serve == nil {
		t.Fatal("serve.go has no serveWeb; this test follows the function that starts the web server")
	}
	// The first call of pkg.name inside serveWeb, as a position; the restore
	// may itself be a helper of this package, so a bare name is looked for too.
	first := func(pkg, name string) token.Pos {
		pos := token.NoPos
		ast.Inspect(serve.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || pos != token.NoPos {
				return pos == token.NoPos
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fun.X.(*ast.Ident); ok && x.Name == pkg && fun.Sel.Name == name {
					pos = call.Pos()
				}
			case *ast.Ident:
				if pkg == "" && fun.Name == name {
					pos = call.Pos()
				}
			}
			return true
		})
		return pos
	}
	restore := first("tools", "SetSandboxOverride")
	if helper := first("", "restoreSandboxOverride"); helper != token.NoPos && (restore == token.NoPos || helper < restore) {
		restore = helper
	}
	manager := first("web", "NewManager")
	if restore == token.NoPos || manager == token.NoPos {
		t.Fatalf("serveWeb restores the override at %v and builds the Manager at %v; both are expected in it",
			fset.Position(restore), fset.Position(manager))
	}
	if restore > manager {
		t.Errorf("the saved sandbox mode is restored at %v, after the Manager is built at %v: "+
			"the Manager's start-up report, and the sandbox's own, are written before the mode in effect is known",
			fset.Position(restore), fset.Position(manager))
	}
}

// The company's CA (init/ca) reaches the commands through the environment the
// sandbox reads once, at its first use, and through the environment every child
// process inherits. So it is set up first in serveWeb: before the sandbox
// override is restored, before the Manager is built, and before the policy is
// first read; no command, MCP server or terminal starts before any of them.
func TestCompanyCAIsSetUpBeforeAnythingReadsTheSandbox(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "serve.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var serve *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "serveWeb" {
			serve = fn
		}
	}
	if serve == nil {
		t.Fatal("serve.go has no serveWeb; this test follows the function that starts the web server")
	}
	first := func(pkg, name string) token.Pos {
		pos := token.NoPos
		ast.Inspect(serve.Body, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok && pos == token.NoPos {
				if fun, ok := call.Fun.(*ast.SelectorExpr); ok {
					if x, ok := fun.X.(*ast.Ident); ok && x.Name == pkg && fun.Sel.Name == name {
						pos = call.Pos()
					}
				}
			}
			return pos == token.NoPos
		})
		return pos
	}
	setup := first("tools", "SetupCompanyCA")
	if setup == token.NoPos {
		t.Fatal("serveWeb does not set up the company's CA for the commands")
	}
	for _, later := range []struct{ pkg, name string }{{"tools", "SetSandboxOverride"}, {"tools", "InitSandbox"}, {"web", "NewManager"}} {
		if pos := first(later.pkg, later.name); pos != token.NoPos && pos < setup {
			t.Errorf("%s.%s is called at %v, before the company's CA is set up at %v", later.pkg, later.name, fset.Position(pos), fset.Position(setup))
		}
	}
}
