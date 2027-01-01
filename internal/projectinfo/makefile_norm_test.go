package projectinfo

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var makeTargetLine = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*:([^=]|$)`)

// makeTargets relève les cibles d'un Makefile et leur recette (lignes
// indentées par une tabulation). Les affectations (:=, ?=, ::=) et les
// commentaires ne sont pas des cibles. La clé ".PHONY" donne la liste des
// cibles déclarées.
func makeTargets(src string) map[string][]string {
	targets := map[string][]string{}
	current := ""
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "\t") {
			if current != "" {
				targets[current] = append(targets[current], strings.TrimSpace(line))
			}
			continue
		}
		current = ""
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := makeTargetLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		if name == ".PHONY" {
			rest := strings.TrimSpace(line[strings.Index(line, ":")+1:])
			targets[".PHONY"] = append(targets[".PHONY"], strings.Fields(rest)...)
			continue
		}
		current = name
		if _, ok := targets[name]; !ok {
			targets[name] = nil
		}
	}
	return targets
}

func TestMakeTargets_IgnoresAssignmentsAndComments(t *testing.T) {
	src := ".PHONY: a b\n# c: commentaire\nV ?= latest\nW := x\na:\n\techo $(V)\nb: a\n\techo b\n"
	got := makeTargets(src)
	if _, ok := got["V"]; ok {
		t.Error("affectation ?= prise pour une cible")
	}
	if _, ok := got["W"]; ok {
		t.Error("affectation := prise pour une cible")
	}
	if _, ok := got["c"]; ok {
		t.Error("commentaire pris pour une cible")
	}
	if r := got["a"]; len(r) != 1 || r[0] != "echo $(V)" {
		t.Errorf("recette de a = %q", r)
	}
	if p := got[".PHONY"]; len(p) != 2 {
		t.Errorf(".PHONY = %q", p)
	}
}

func readMakefile(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	return makeTargets(string(b))
}

func checkGoRunTarget(t *testing.T, name, tool, hint string) {
	t.Helper()
	targets := readMakefile(t)
	recipe, ok := targets[name]
	if !ok {
		t.Fatalf("ajoute la cible `%s` au Makefile (%s)", name, hint)
	}
	phony := false
	for _, p := range targets[".PHONY"] {
		phony = phony || p == name
	}
	if !phony {
		t.Errorf("la cible `%s` doit figurer dans .PHONY", name)
	}
	joined := strings.Join(recipe, "\n")
	if !strings.Contains(joined, "go run "+tool+"@") || !strings.Contains(joined, "./...") {
		t.Errorf("la recette de `%s` doit lancer `go run %s@<version> ./...` (%s) ; recette : %q", name, tool, hint, recipe)
	}
}

func TestMakefile_HasVulnTarget(t *testing.T) {
	checkGoRunTarget(t, "vuln", "golang.org/x/vuln/cmd/govulncheck",
		"`go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...` — audit SEC-15")
}

func TestMakefile_HasLintTarget(t *testing.T) {
	checkGoRunTarget(t, "lint", "honnef.co/go/tools/cmd/staticcheck",
		"`go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...` — audit QUA-07")
}

func TestGoMod_AnalysisToolsStayOutOfModule(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mod := range []string{"golang.org/x/vuln", "honnef.co/go/tools"} {
		if strings.Contains(string(b), mod) {
			t.Errorf("outil d'analyse %s ajouté à go.mod : il doit être lancé par `go run …@version` (audit SEC-15, QUA-07)", mod)
		}
	}
}

// La couverture se mesure aussi avec les tests d'intégration, sur la
// machine qui a les secrets (audit QUA-08).
func TestMakefile_HasCoverIntegrationTarget(t *testing.T) {
	const name = "cover-integration"
	targets := readMakefile(t)
	recipe, ok := targets[name]
	if !ok {
		t.Fatalf("ajoute la cible `%s` au Makefile : `go test -tags=integration -coverprofile=coverage-integration.out ./...` puis `go tool cover -func=coverage-integration.out` (audit QUA-08)", name)
	}
	phony := false
	for _, p := range targets[".PHONY"] {
		phony = phony || p == name
	}
	if !phony {
		t.Errorf("la cible `%s` doit figurer dans .PHONY", name)
	}
	joined := strings.Join(recipe, "\n")
	for _, want := range []string{"go test", "-tags=integration", "-coverprofile=", "./...", "go tool cover -func"} {
		if !strings.Contains(joined, want) {
			t.Errorf("la recette de `%s` doit contenir %q (mesure de la couverture avec les tests d'intégration, audit QUA-08) ; recette : %q", name, want, recipe)
		}
	}
}
