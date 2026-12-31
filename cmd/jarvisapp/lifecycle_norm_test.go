package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Normes de l'arrêt propre (audit SEC-07, QUA-03), vérifiées sur le source
// de main.go : un nouveau lancement oublié fait échouer le test.

func parseMainFile(t *testing.T) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return fset, f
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
	fset, f := parseMainFile(t)
	ast.Inspect(f, func(n ast.Node) bool {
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
	fset, f := parseMainFile(t)
	viaLifecycle := false
	ast.Inspect(f, func(n ast.Node) bool {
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
		t.Error("main.go ne sert pas l'application par lc.Serve (audit SEC-07)")
	}
}

func TestMain_DeployerRestartStopsTheApp(t *testing.T) {
	_, f := parseMainFile(t)
	seen, withRestart := false, false
	ast.Inspect(f, func(n ast.Node) bool {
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
		t.Fatal("aucun deploy.Deployer{…} dans main.go")
	}
	if !withRestart {
		t.Error("deploy.Deployer sans Restart : syscall.Exec remplacerait le processus sans arrêt propre (audit QUA-03) — Restart: lc.Restarter(deploy.Exec)")
	}
}
