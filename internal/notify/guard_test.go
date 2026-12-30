package notify

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Garde : les notifications ne sortent jamais de la machine. Aucun service
// de push, aucun appel réseau : c'est la page qui interroge Jarvis. La base
// (locale ou Atlas, déjà couverte par les exceptions) est le seul accès
// réseau, confiné à mongo_store.go.
func TestNotify_NoNetworkImports(t *testing.T) {
	forbidden := map[string]bool{"net": true, "net/http": true, "net/url": true, "net/smtp": true,
		"net/rpc": true, "crypto/tls": true, "os/exec": true}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if forbidden[p] || strings.HasPrefix(p, "net/") {
				t.Errorf("%s importe %s : les notifications ne font aucun appel réseau", name, p)
			}
			if strings.HasPrefix(p, "go.mongodb.org/") && name != "mongo_store.go" {
				t.Errorf("%s importe %s : seul mongo_store.go touche la base", name, p)
			}
		}
	}
	if checked == 0 {
		t.Fatal("aucun fichier vérifié")
	}
}
