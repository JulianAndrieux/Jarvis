package appmap

import (
	"reflect"
	"testing"
)

func TestTables_Section(t *testing.T) {
	md := "# Titre\n\n| hors | section |\n\n" +
		"## Voulue\n\ntexte\n\n" +
		"| A | B |\n| --- | :-: |\n|  1  | `x` \\| y |\n| 2 | **z** |\n\n" +
		"## Suivante\n\n| 3 | 4 |\n"
	got := tables(md, "## Voulue")
	want := [][]string{{"1", "x | y"}, {"2", "z"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("tables = %q, veut %q", got, want)
	}
	if tables(md, "## Absente") != nil {
		t.Error("section absente : aucune ligne")
	}
	if tables(md, "## Vou") != nil {
		t.Error("le titre doit être exact")
	}
}

func TestPackageRoles(t *testing.T) {
	md := "## Binaires\n\n| Binaire | Rôle |\n|---|---|\n| `cmd/jarvis` | La CLI |\n\n" +
		"## Paquets\n\n**Pipeline**\n\n| Paquet | Rôle | Ports |\n|---|---|---|\n" +
		"| `internal/triage` | Couche texte | `TextExtractor` |\n| total | pas un paquet | — |\n\n" +
		"**Données**\n\n| Paquet | Rôle | Ports |\n|---|---|---|\n| `internal/notes` | Notes | — |\n"
	got := PackageRoles(md)
	want := map[string]PackageDoc{
		"cmd/jarvis":      {Role: "La CLI", Domain: "Binaires"},
		"internal/triage": {Role: "Couche texte", Domain: "Pipeline"},
		"internal/notes":  {Role: "Notes", Domain: "Données"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PackageRoles = %+v, veut %+v", got, want)
	}
}
