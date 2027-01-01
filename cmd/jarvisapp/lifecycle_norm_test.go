package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Normes de l'arrêt propre (audit SEC-07, QUA-03), vérifiées sur le source
// du câblage — main.go, flags.go et les wire_*.go (audit QUA-02) : un
// nouveau lancement oublié fait échouer le test. Un câblage écrit hors de
// ces fichiers échapperait aux normes : il va dans un wire_*.go.

// wiringFiles : les fichiers du câblage de l'application, tests exclus.
func wiringFiles(t *testing.T) []string {
	t.Helper()
	if _, err := os.Stat("main.go"); err != nil {
		t.Fatalf("main.go absent : %v", err)
	}
	files := []string{"main.go"}
	if _, err := os.Stat("flags.go"); err == nil {
		files = append(files, "flags.go")
	}
	wires, err := filepath.Glob("wire_*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range wires {
		if !strings.HasSuffix(w, "_test.go") {
			files = append(files, w)
		}
	}
	return files
}

func parseWiringFiles(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	var out []*ast.File
	for _, name := range wiringFiles(t) {
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
	return fset, out
}

// inspectAll parcourt chaque fichier du câblage.
func inspectAll(files []*ast.File, fn func(ast.Node) bool) {
	for _, f := range files {
		ast.Inspect(f, fn)
	}
}

func TestWiringFiles_IncludeWireFiles(t *testing.T) {
	files := wiringFiles(t)
	if files[0] != "main.go" {
		t.Fatalf("premier fichier : %s", files[0])
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			t.Errorf("%s : un test n'est pas du câblage", f)
		}
	}
	// Le câblage est bien sorti de main.go (audit QUA-02).
	if len(files) < 5 {
		t.Errorf("fichiers du câblage : %v — attendu main.go, flags.go et des wire_*.go", files)
	}
}

// isSelectorCall : expr est un appel pkg.name(...).
func isSelectorCall(expr ast.Expr, pkg, name string) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

func TestMain_NoGoroutineOnContextBackground(t *testing.T) {
	fset, files := parseWiringFiles(t)
	inspectAll(files, func(n ast.Node) bool {
		g, ok := n.(*ast.GoStmt)
		if !ok {
			return true
		}
		found := false
		ast.Inspect(g.Call, func(m ast.Node) bool {
			if e, ok := m.(ast.Expr); ok && isSelectorCall(e, "context", "Background") {
				found = true
			}
			return !found
		})
		if found {
			t.Errorf("%s : goroutine sur context.Background() — lance la boucle par lc.Go(nom, …) : elle doit s'arrêter avec l'application (audit QUA-03)", fset.Position(g.Pos()))
		}
		return true
	})
}

func TestMain_ServesThroughLifecycle(t *testing.T) {
	fset, files := parseWiringFiles(t)
	viaLifecycle := false
	inspectAll(files, func(n ast.Node) bool {
		e, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		for _, name := range []string{"Serve", "ListenAndServe", "ListenAndServeTLS", "ServeTLS"} {
			if isSelectorCall(e, "http", name) {
				t.Errorf("%s : http.%s sert sans délais ni arrêt propre — passe par lc.Serve (audit SEC-07)", fset.Position(e.Pos()), name)
			}
		}
		if isSelectorCall(e, "lc", "Serve") {
			viaLifecycle = true
		}
		return true
	})
	if !viaLifecycle {
		t.Error("main.go et les wire_*.go ne servent pas l'application par lc.Serve (audit SEC-07)")
	}
}

func TestMain_DeployerRestartStopsTheApp(t *testing.T) {
	_, files := parseWiringFiles(t)
	seen, withRestart := false, false
	inspectAll(files, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Deployer" {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "deploy" {
			return true
		}
		seen = true
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Restart" {
					withRestart = true
				}
			}
		}
		return true
	})
	if !seen {
		t.Fatal("aucun deploy.Deployer{…} dans main.go ni les wire_*.go")
	}
	if !withRestart {
		t.Error("deploy.Deployer sans Restart : syscall.Exec remplacerait le processus sans arrêt propre (audit QUA-03) — Restart: lc.Restarter(deploy.Exec)")
	}
}
