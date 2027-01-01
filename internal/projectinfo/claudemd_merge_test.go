package projectinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// CLAUDE.md garde une entrée courte par ticket récent, docs/jalons.md
// l'historique détaillé (ticket Audit 18, QUA-06) : la page Architecture
// les réunit, sans doublon, le détail de l'historique l'emportant.
func TestMergeProjectDocs(t *testing.T) {
	main := ParseProjectDoc(`# Jarvis

## Contraintes
- Go.

## État des jalons
- **Jalon 3 — c : fait.**
  - court
- **Ticket « nouveau » : fait.**
  - seulement ici

## Décisions tranchées
- une décision
`)
	history := ParseProjectDoc(`# Historique

## État des jalons
- **Jalon 1 — a : fait.**
  - un
- **Jalon 2 — b : fait.**
  - deux

### Setup
du setup

- **Jalon 3 — c : fait.**
  - long
  - très long

## Atelier de code
un atelier

## Contraintes
ancienne version
`)
	d := MergeProjectDocs(main, history)
	var got []string
	for _, m := range d.Milestones {
		got = append(got, m.Number+"|"+m.Title)
	}
	want := []string{"1|a", "2|b", "3|c", "|Ticket « nouveau »"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("milestones = %q, want %q", got, want)
	}
	if !strings.Contains(d.Milestones[2].Body, "très long") {
		t.Errorf("jalon 3 should keep the history body, got %q", d.Milestones[2].Body)
	}
	if len(d.References) != 1 || d.References[0].Title != "Setup" {
		t.Errorf("references = %+v", d.References)
	}
	var titles []string
	for _, s := range d.Sections {
		titles = append(titles, s.Title)
	}
	if strings.Join(titles, ",") != "Contraintes,Décisions tranchées,Atelier de code" {
		t.Errorf("sections = %q", titles)
	}
	if s, _ := d.Section("Contraintes"); s.Body != "- Go." {
		t.Errorf("section of main must win, got %q", s.Body)
	}
}

func TestReadProjectDoc(t *testing.T) {
	const claude = "# J\n\n## Contraintes\n- Go.\n\n## État des jalons\n- **Jalon 2 — b : fait.**\n"
	const jalons = "# H\n\n## État des jalons\n- **Jalon 1 — a : fait.**\n  - détail\n"

	t.Run("both files", func(t *testing.T) {
		dir := t.TempDir()
		os.MkdirAll(filepath.Join(dir, "docs"), 0o755)
		os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(claude), 0o644)
		os.WriteFile(filepath.Join(dir, MilestonesPath), []byte(jalons), 0o644)
		old := time.Now().Add(-time.Hour).Truncate(time.Second)
		recent := time.Now().Truncate(time.Second)
		os.Chtimes(filepath.Join(dir, "CLAUDE.md"), old, old)
		os.Chtimes(filepath.Join(dir, MilestonesPath), recent, recent)
		d, mod, err := ReadProjectDoc(dir)
		if err != nil {
			t.Fatalf("error = %v", err)
		}
		if len(d.Milestones) != 2 || d.Milestones[0].Title != "a" || d.Milestones[1].Title != "b" {
			t.Errorf("milestones = %+v", d.Milestones)
		}
		if !mod.Equal(recent) {
			t.Errorf("modified = %v, want %v", mod, recent)
		}
	})
	t.Run("no history", func(t *testing.T) {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(claude), 0o644)
		d, _, err := ReadProjectDoc(dir)
		if err != nil || len(d.Milestones) != 1 || d.Milestones[0].Title != "b" {
			t.Errorf("= %+v, %v", d.Milestones, err)
		}
	})
	t.Run("no CLAUDE.md", func(t *testing.T) {
		_, _, err := ReadProjectDoc(t.TempDir())
		if err == nil || !strings.HasPrefix(err.Error(), "CLAUDE.md :") {
			t.Errorf("error = %v", err)
		}
	})
}
