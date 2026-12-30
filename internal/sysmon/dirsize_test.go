package sysmon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeSized(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMeasureDir(t *testing.T) {
	root := t.TempDir()
	writeSized(t, filepath.Join(root, "a.txt"), 100)
	writeSized(t, filepath.Join(root, "backups", "x.gz"), 5000)
	writeSized(t, filepath.Join(root, "backups", "complet", "y.gz"), 3000)
	writeSized(t, filepath.Join(root, "logs", "app.log"), 200)
	// Un lien vers un gros fichier hors de l'arbre ne compte pas.
	outside := filepath.Join(t.TempDir(), "big")
	writeSized(t, outside, 1<<20)
	if err := os.Symlink(outside, filepath.Join(root, "lien")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "lien-dossier")); err != nil {
		t.Fatal(err)
	}

	d := MeasureDir(context.Background(), root, 1)
	if d.Err != "" || d.Partial {
		t.Fatalf("mesure : %+v", d)
	}
	if d.Bytes != 8300 || d.Files != 4 {
		t.Errorf("total = %d o / %d fichiers, veut 8300 / 4", d.Bytes, d.Files)
	}
	if len(d.Children) != 2 {
		t.Fatalf("enfants = %+v", d.Children)
	}
	if d.Children[0].Label != "backups" || d.Children[0].Bytes != 8000 || d.Children[1].Label != "logs" {
		t.Errorf("enfants pas triés par taille : %+v", d.Children)
	}
	if len(d.Children[0].Children) != 0 {
		t.Error("profondeur 1 dépassée")
	}
}

func TestMeasureDir_UnreadableIsPartial(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lit tout")
	}
	root := t.TempDir()
	locked := filepath.Join(root, "verrou")
	writeSized(t, filepath.Join(locked, "f"), 10)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if d := MeasureDir(context.Background(), root, 0); !d.Partial {
		t.Errorf("dossier illisible non signalé : %+v", d)
	}
}

func TestMeasureDir_CancelledIsPartialAndMissingIsError(t *testing.T) {
	root := t.TempDir()
	writeSized(t, filepath.Join(root, "f"), 10)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if d := MeasureDir(ctx, root, 0); !d.Partial {
		t.Errorf("contexte annulé : %+v", d)
	}
	if d := MeasureDir(context.Background(), filepath.Join(root, "nope"), 0); d.Err == "" {
		t.Error("dossier absent : erreur attendue")
	}
}

func TestDirSizer(t *testing.T) {
	root := t.TempDir()
	writeSized(t, filepath.Join(root, "f"), 42)
	ds := &DirSizer{Roots: []DirRoot{{Label: "Jarvis", Path: root}}, Interval: time.Hour}
	if sizes, at := ds.Sizes(); len(sizes) != 0 || !at.IsZero() {
		t.Fatal("tailles avant le premier passage")
	}
	ds.Measure(context.Background())
	sizes, at := ds.Sizes()
	if len(sizes) != 1 || sizes[0].Bytes != 42 || sizes[0].Label != "Jarvis" || at.IsZero() {
		t.Errorf("tailles = %+v", sizes)
	}
}
