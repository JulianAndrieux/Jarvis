package watch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// writeAt écrit rel (chemin relatif avec sous-dossiers) sous dir.
func writeAt(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

type call struct{ dir, name, content string }

func recorder(calls *[]call, mu *sync.Mutex, ret error) func(context.Context, string, string, []byte) error {
	return func(ctx context.Context, relDir, filename string, content []byte) error {
		mu.Lock()
		defer mu.Unlock()
		*calls = append(*calls, call{relDir, filename, string(content)})
		return ret
	}
}

// Le dossier surveillé parcourt ses sous-dossiers et dit à OnFile où
// chaque fichier se trouvait : l'arborescence importée est gardée.
func TestWatcher_RecursesAndReportsRelativeDir(t *testing.T) {
	dir := t.TempDir()
	writeAt(t, dir, "a.pdf", "A")
	writeAt(t, dir, "Factures/2025/b.pdf", "B")
	writeAt(t, dir, "Factures/c.docx", "C")

	var calls []call
	var mu sync.Mutex
	w := &Watcher{Dir: dir, OnFile: recorder(&calls, &mu, nil)}
	w.tick(context.Background())

	want := map[call]bool{{"", "a.pdf", "A"}: true, {"Factures/2025", "b.pdf", "B"}: true, {"Factures", "c.docx", "C"}: true}
	if len(calls) != 3 {
		t.Fatalf("appels = %+v", calls)
	}
	for _, c := range calls {
		if !want[c] {
			t.Errorf("appel inattendu %+v", c)
		}
	}
	for _, rel := range []string{"processed/a.pdf", "processed/Factures/2025/b.pdf", "processed/Factures/c.docx"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s absent : %v", rel, err)
		}
	}
	// Second passage : rien de nouveau (rien n'est retraité depuis processed/).
	w.tick(context.Background())
	if len(calls) != 3 {
		t.Errorf("%d appels après un second passage, veut 3", len(calls))
	}
}

func TestWatcher_SkipsReservedHiddenAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{".processing/x.pdf", "processed/x.pdf", "failed/x.pdf", "duplicates/x.pdf", ".git/config", "Sous/.cache/y.pdf", "Sous/~$verrou.docx"} {
		writeAt(t, dir, rel, "x")
	}
	outside := t.TempDir()
	writeAt(t, outside, "secret.pdf", "S")
	if err := os.Symlink(filepath.Join(outside, "secret.pdf"), filepath.Join(dir, "lien.pdf")); err != nil {
		t.Skip("liens symboliques indisponibles")
	}
	if err := os.Symlink(outside, filepath.Join(dir, "lien-dossier")); err != nil {
		t.Fatal(err)
	}

	var calls []call
	var mu sync.Mutex
	w := &Watcher{Dir: dir, OnFile: recorder(&calls, &mu, nil)}
	w.tick(context.Background())
	if len(calls) != 0 {
		t.Errorf("appels = %+v, veut aucun", calls)
	}
}

func TestWatcher_DuplicateGoesToDuplicates(t *testing.T) {
	dir := t.TempDir()
	writeAt(t, dir, "Sous/a.pdf", "A")
	var calls []call
	var mu sync.Mutex
	w := &Watcher{Dir: dir, OnFile: recorder(&calls, &mu, fmt.Errorf("%w dans /X", ErrDuplicate))}
	w.tick(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "duplicates", "Sous", "a.pdf")); err != nil {
		t.Errorf("doublon absent de duplicates/Sous/ : %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "failed", "Sous", "a.pdf")); !os.IsNotExist(err) {
		t.Error("un doublon n'est pas un échec")
	}
}

func TestWatcher_FailureKeepsRelativeDir(t *testing.T) {
	dir := t.TempDir()
	writeAt(t, dir, "Sous/a.pdf", "A")
	var calls []call
	var mu sync.Mutex
	w := &Watcher{Dir: dir, OnFile: recorder(&calls, &mu, errors.New("boum"))}
	w.tick(context.Background())
	if _, err := os.Stat(filepath.Join(dir, "failed", "Sous", "a.pdf")); err != nil {
		t.Errorf("échec absent de failed/Sous/ : %v", err)
	}
}

// L'arriéré borne ce qui est pris en charge : le reste attend sur le
// disque, où un redémarrage ne le marque pas en échec.
func TestWatcher_RespectsMaxBacklog(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"1.pdf", "2.pdf", "3.pdf", "4.pdf", "5.pdf"} {
		writeAt(t, dir, n, n)
	}
	backlog := 48
	var calls []call
	var mu sync.Mutex
	w := &Watcher{Dir: dir, MaxBacklog: 50,
		Backlog: func(ctx context.Context) (int, error) { return backlog, nil },
		OnFile:  recorder(&calls, &mu, nil),
	}
	w.tick(context.Background())
	if len(calls) != 2 {
		t.Fatalf("%d fichiers pris, veut 2 (arriéré 48/50)", len(calls))
	}
	left, _ := os.ReadDir(dir)
	n := 0
	for _, e := range left {
		if !e.IsDir() {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d fichiers restés en place, veut 3", n)
	}
	backlog = 0
	w.tick(context.Background())
	if len(calls) != 5 {
		t.Errorf("%d fichiers après l'arriéré résorbé, veut 5", len(calls))
	}

	// Un doublon ne consomme pas de place.
	writeAt(t, dir, "d1.pdf", "x")
	writeAt(t, dir, "d2.pdf", "y")
	backlog = 49
	dups := 0
	w.OnFile = func(ctx context.Context, relDir, filename string, content []byte) error {
		dups++
		return ErrDuplicate
	}
	w.tick(context.Background())
	if dups != 2 {
		t.Errorf("%d doublons traités, veut 2 (un doublon ne compte pas dans l'arriéré)", dups)
	}

	// Arriéré illisible : rien n'est pris.
	writeAt(t, dir, "z.pdf", "z")
	w.Backlog = func(ctx context.Context) (int, error) { return 0, errors.New("base injoignable") }
	called := false
	w.OnFile = func(ctx context.Context, relDir, filename string, content []byte) error { called = true; return nil }
	w.tick(context.Background())
	if called {
		t.Error("arriéré illisible : aucun fichier ne doit être pris")
	}
}
