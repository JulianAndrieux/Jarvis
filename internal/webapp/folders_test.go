package webapp

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCleanFolderName(t *testing.T) {
	for in, want := range map[string]string{
		"  Factures ":    "Factures",
		"e\u0301t\u00e9": "\u00e9t\u00e9", // NFD (macOS) -> NFC
		"2025":           "2025",
	} {
		got, err := CleanFolderName(in)
		if err != nil || got != want {
			t.Errorf("CleanFolderName(%q) = (%q, %v), veut %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", ".", "..", "a/b", `a\b`, "a\x01", strings.Repeat("x", 256)} {
		if _, err := CleanFolderName(bad); !errors.Is(err, ErrInvalidFolderName) {
			t.Errorf("CleanFolderName(%q) : err = %v, veut ErrInvalidFolderName", bad, err)
		}
	}
}

func TestParseFolderPath(t *testing.T) {
	for _, in := range []string{"/Factures/2025", `Factures\2025`, " /Factures//2025/ "} {
		got, err := ParseFolderPath(in)
		if err != nil || !reflect.DeepEqual(got, []string{"Factures", "2025"}) {
			t.Errorf("ParseFolderPath(%q) = (%v, %v)", in, got, err)
		}
	}
	for _, root := range []string{"", "/", "  "} {
		got, err := ParseFolderPath(root)
		if err != nil || len(got) != 0 {
			t.Errorf("ParseFolderPath(%q) = (%v, %v), veut la racine", root, got, err)
		}
	}
	if _, err := ParseFolderPath("/A/../B"); !errors.Is(err, ErrInvalidFolderName) {
		t.Errorf("un segment .. doit être refusé, err = %v", err)
	}
}

func sampleTree() *FolderTree {
	return NewFolderTree([]Folder{
		{ID: "a", Name: "Archives"},
		{ID: "b", ParentID: "a", Name: "Banque"},
		{ID: "c", ParentID: "b", Name: "Comptes"},
		{ID: "f", Name: "Factures"},
		{ID: "o", ParentID: "inconnu", Name: "Orphelin"},
	})
}

func TestFolderTree(t *testing.T) {
	tr := sampleTree()
	if got := tr.Path("c"); got != "/Archives/Banque/Comptes" {
		t.Errorf("Path(c) = %q", got)
	}
	if got := tr.Path(""); got != "/" {
		t.Errorf("Path(racine) = %q", got)
	}
	if got := tr.Path("o"); got != "/Orphelin" {
		t.Errorf("un parent inconnu est rattaché à la racine : Path(o) = %q", got)
	}
	if id, ok := tr.Resolve("/archives/BANQUE"); !ok || id != "b" {
		t.Errorf("Resolve insensible à la casse = (%q, %v)", id, ok)
	}
	if id, ok := tr.Resolve("/"); !ok || id != "" {
		t.Errorf("Resolve(/) = (%q, %v)", id, ok)
	}
	if _, ok := tr.Resolve("/Archives/Rien"); ok {
		t.Error("Resolve d'un chemin absent doit échouer")
	}
	var names []string
	for _, f := range tr.Children("") {
		names = append(names, f.Name)
	}
	if !reflect.DeepEqual(names, []string{"Archives", "Factures", "Orphelin"}) {
		t.Errorf("Children(racine) = %v", names)
	}
	if got := tr.Descendants("a"); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("Descendants(a) = %v", got)
	}
	var crumbs []string
	for _, f := range tr.Breadcrumb("c") {
		crumbs = append(crumbs, f.Name)
	}
	if !reflect.DeepEqual(crumbs, []string{"Archives", "Banque", "Comptes"}) {
		t.Errorf("Breadcrumb(c) = %v", crumbs)
	}
	if !tr.IsDescendant("c", "a") || tr.IsDescendant("a", "c") || !tr.IsDescendant("a", "a") {
		t.Error("IsDescendant incohérent")
	}
	all := tr.All()
	if len(all) != 5 || all[0].ID != "a" || all[1].Depth != 1 || all[2].Depth != 2 {
		t.Errorf("All() = %+v", all)
	}
}

// Une boucle dans les données (A sous B sous A) ne doit jamais faire
// tourner Path sans fin.
func TestFolderTree_CycleInDataIsBounded(t *testing.T) {
	tr := NewFolderTree([]Folder{{ID: "a", ParentID: "b", Name: "A"}, {ID: "b", ParentID: "a", Name: "B"}})
	if p := tr.Path("a"); p == "" {
		t.Error("Path vide")
	}
	_ = tr.Descendants("a")
	_ = tr.All()
}
