package projectinfo

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// slogMigrated : fichiers et paquets passés au journal structuré (audit
// QUA-09). La migration est progressive : un paquet migré s'ajoute ici.
var slogMigrated = []string{
	"cmd/jarvisapp/main.go",
	"internal/webapp",
	"internal/tickets",
	"internal/logging",
}

var unstructuredLog = regexp.MustCompile(`fmt\.Fprint(f|ln)?\(os\.Stderr|\blog\.(Print|Printf|Println|Fatal|Fatalf|Fatalln)\(`)

// TestSlogMigratedPackages : norme = un test. Dans un paquet migré, plus de
// journal texte libre : slog avec la portée dans le contexte.
func TestSlogMigratedPackages(t *testing.T) {
	root := repoRoot(t)
	for _, entry := range slogMigrated {
		path := filepath.Join(root, entry)
		info, err := os.Stat(path)
		if err != nil {
			t.Errorf("%s : entrée de slogMigrated introuvable (%v) — mettre la liste à jour après un renommage", entry, err)
			continue
		}
		files := []string{path}
		if info.IsDir() {
			files, err = filepath.Glob(filepath.Join(path, "*.go"))
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checkStructuredLog(t, root, f)
		}
	}
}

func checkStructuredLog(t *testing.T, root, path string) {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	rel, _ := filepath.Rel(root, path)
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		if unstructuredLog.MatchString(line) {
			t.Errorf("%s:%d : journal non structuré dans un paquet migré vers log/slog (QUA-09) — utiliser slog.…Context(ctx, msg, \"err\", err) ; la portée (env/user) et logging.WithJob/WithTicket posent job et ticket", rel, n)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}
