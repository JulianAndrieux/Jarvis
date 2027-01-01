package projectinfo

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Norme de longueur (audit QUA-02) : main.go et jobs.go avaient grossi
// jusqu'à près de 1 500 lignes chacun. Le câblage vit dans des wire_*.go
// testés, la gestion des documents dans des fichiers par responsabilité.
var maxLines = map[string]int{
	"cmd/jarvisapp/main.go":   400,
	"internal/webapp/jobs.go": 500,
}

func TestHandWrittenFiles_StayShort(t *testing.T) {
	root := repoRoot(t)
	for rel, max := range maxLines {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if n := bytes.Count(b, []byte("\n")); n > max {
			t.Errorf("%s : %d lignes (> %d) — extrais le câblage dans un wire_*.go testé, ou découpe par responsabilité (audit QUA-02)", rel, n, max)
		}
	}
}

func TestSplitFilesExist(t *testing.T) {
	root := repoRoot(t)
	for _, rel := range []string{
		"cmd/jarvisapp/flags.go",
		"internal/webapp/queue.go",
		"internal/webapp/index.go",
		"internal/webapp/ai.go",
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s : fichier du découpage QUA-02 absent", rel)
		}
	}
}
