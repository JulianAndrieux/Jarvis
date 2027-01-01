package main

import (
	"go/ast"
	"testing"
)

// Norme du bac à sable (audit SEC-17, SEC-13), vérifiée sur le source du
// câblage (main.go, flags.go, wire_*.go) : chaque lanceur de code non fiable reçoit le bac à sable. Un
// nouveau convertisseur ou une nouvelle vérification oubliés font échouer
// le test.
var sandboxedTypes = map[string]map[string]bool{
	"workspace":  {"Checker": true},
	"formats":    {"LocalConverter": true},
	"triage":     {"PdftotextExtractor": true},
	"parsing":    {"PdftoppmRenderer": true},
	"bbox":       {"PdftotextBBoxExtractor": true},
	"claudecode": {"CLI": true},
}

func TestMain_EveryUntrustedRunnerGetsTheSandbox(t *testing.T) {
	fset, files := parseWiringFiles(t)
	seen := map[string]int{}
	inspectAll(files, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || !sandboxedTypes[pkg.Name][sel.Sel.Name] {
			return true
		}
		name := pkg.Name + "." + sel.Sel.Name
		seen[name]++
		for _, e := range lit.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Sandbox" {
					return true
				}
			}
		}
		t.Errorf("%s : %s{…} sans Sandbox: (SEC-17/SEC-13)", fset.Position(lit.Pos()), name)
		return true
	})
	// Garde-fou : la norme voit bien les constructions de main.go.
	for pkg, types := range sandboxedTypes {
		for typ := range types {
			if seen[pkg+"."+typ] == 0 {
				t.Errorf("%s.%s absent de main.go et des wire_*.go : norme périmée ?", pkg, typ)
			}
		}
	}
}
