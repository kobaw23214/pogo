package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Two guards for splitting this package (docs/web-package-split-plan.md, step
// 0). Neither depends on how far the split has got: they hold for the package as
// it is and for every step after.

// The packages split out of web sit below it: none may import web, directly or
// through another package. The compiler only refuses the cycle once it closes;
// this refuses the first import that would start one.
func TestPackagesSplitOutOfWebDoNotImportIt(t *testing.T) {
	const self = "github.com/yosukeno/pogo/web"
	out, err := exec.Command("go", "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, "./...").Output()
	if err != nil {
		// As wire/wire_test.go: the Linux run (scripts/test-linux.sh) executes
		// prebuilt test binaries where there is no go tool; macOS runs this.
		t.Skipf("go list unavailable: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == self {
			continue
		}
		for _, dep := range fields[1:] {
			if dep == self {
				t.Errorf("%s imports %s; a package split out of web must sit below it", fields[0], self)
			}
		}
	}
}

// Moving a feature's handlers out of web must not drop or change a route. The
// patterns registered on the server's mux are read from the source, here and in
// the packages split out of it, and compared with testdata/routes.txt. A route
// added or removed on purpose updates the file: POGO_UPDATE_ROUTES=1 go test
// -run TestRoutesAreTheRecordedOnes ./web/.
func TestRoutesAreTheRecordedOnes(t *testing.T) {
	routes, unresolved := registeredRoutes(t, ".")
	for _, u := range unresolved {
		t.Errorf("a route pattern the inventory cannot read: %s (use string constants or literals)", u)
	}
	got := strings.Join(routes, "\n") + "\n"
	golden := filepath.Join("testdata", "routes.txt")
	if os.Getenv("POGO_UPDATE_ROUTES") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (create it with POGO_UPDATE_ROUTES=1)", err)
	}
	if got == string(want) {
		return
	}
	have, had := map[string]bool{}, map[string]bool{}
	for _, r := range routes {
		have[r] = true
	}
	for _, r := range strings.Split(strings.TrimSpace(string(want)), "\n") {
		had[r] = true
		if !have[r] {
			t.Errorf("route gone: %s", r)
		}
	}
	for _, r := range routes {
		if !had[r] {
			t.Errorf("route new: %s", r)
		}
	}
	t.Log("if the change is meant, update testdata/routes.txt with POGO_UPDATE_ROUTES=1")
}

// registeredRoutes lists every pattern passed to a mux's Handle or HandleFunc
// in the non-test files under dir, one line per registration, sorted. A
// pattern is a string literal, a string constant (in any of these files, by
// name) or a concatenation of those.
func registeredRoutes(t *testing.T, dir string) (routes, unresolved []string) {
	t.Helper()
	fset := token.NewFileSet()
	var files []*ast.File
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "testdata" || d.Name() == "ui" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) && path != dir {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	for _, f := range files {
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i < len(vs.Values) {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if s, err := strconv.Unquote(lit.Value); err == nil {
								consts[name.Name] = s
							}
						}
					}
				}
			}
		}
	}
	// eval gives every value a pattern can take: a loop over a list of string
	// literals registers one route per element.
	var eval func(ast.Expr, map[string][]string) ([]string, bool)
	eval = func(e ast.Expr, local map[string][]string) ([]string, bool) {
		switch e := e.(type) {
		case *ast.BasicLit:
			if e.Kind == token.STRING {
				s, err := strconv.Unquote(e.Value)
				return []string{s}, err == nil
			}
		case *ast.Ident:
			if v, ok := local[e.Name]; ok {
				return v, true
			}
			if s, ok := consts[e.Name]; ok {
				return []string{s}, true
			}
		case *ast.SelectorExpr:
			if s, ok := consts[e.Sel.Name]; ok {
				return []string{s}, true
			}
		case *ast.BinaryExpr:
			if e.Op == token.ADD {
				a, ok1 := eval(e.X, local)
				b, ok2 := eval(e.Y, local)
				var out []string
				for _, x := range a {
					for _, y := range b {
						out = append(out, x+y)
					}
				}
				return out, ok1 && ok2
			}
		case *ast.ParenExpr:
			return eval(e.X, local)
		}
		return nil, false
	}
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// The function's own string names: base := "...", const prefix =
			// "...", and for _, action := range []string{...}.
			local := map[string][]string{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.AssignStmt:
					if n.Tok == token.DEFINE && len(n.Lhs) == len(n.Rhs) {
						for i, lhs := range n.Lhs {
							if id, ok := lhs.(*ast.Ident); ok {
								if v, ok := eval(n.Rhs[i], local); ok {
									local[id.Name] = v
								}
							}
						}
					}
				case *ast.ValueSpec:
					for i, name := range n.Names {
						if i < len(n.Values) {
							if v, ok := eval(n.Values[i], local); ok {
								local[name.Name] = v
							}
						}
					}
				case *ast.RangeStmt:
					if id, ok := n.Value.(*ast.Ident); ok {
						if lit, ok := n.X.(*ast.CompositeLit); ok {
							var values []string
							for _, elt := range lit.Elts {
								if v, ok := eval(elt, local); ok {
									values = append(values, v...)
								}
							}
							if len(values) == len(lit.Elts) {
								local[id.Name] = values
							}
						}
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || len(n.Args) < 2 || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
						return true
					}
					recv := ""
					switch x := sel.X.(type) {
					case *ast.Ident:
						recv = x.Name
					case *ast.SelectorExpr:
						recv = x.Sel.Name
					}
					if recv != "mux" {
						return true
					}
					if v, ok := eval(n.Args[0], local); ok {
						routes = append(routes, v...)
					} else {
						unresolved = append(unresolved, fset.Position(n.Pos()).String())
					}
				}
				return true
			})
		}
	}
	sort.Strings(routes)
	return routes, unresolved
}
