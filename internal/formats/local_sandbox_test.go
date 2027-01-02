//go:build sandbox

package formats

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
)

// Comme en service : l'original est posé directement dans /tmp. Lier tout
// son dossier rendait /tmp en lecture seule, et LibreOffice refusait de
// démarrer (« no valid pipe path found », vu sur la machine de test).
func TestReal_SandboxedConversionOfAFileInTmp(t *testing.T) {
	sb, _, err := sandbox.Detect(context.Background(), "on", "bwrap")
	if err != nil {
		t.Skip(err)
	}
	for _, name := range []string{"facture.docx", "releve.xlsx"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "formats", name))
			if err != nil {
				t.Fatal(err)
			}
			src, err := os.CreateTemp("/tmp", "jarvis-job-*"+filepath.Ext(name))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(src.Name()) })
			if _, err := src.Write(data); err != nil {
				t.Fatal(err)
			}
			src.Close()
			c := &LocalConverter{Sandbox: sb, ProfileDir: t.TempDir()}
			pdf, err := c.soffice(context.Background(), t.TempDir(), src.Name(), "pdf", "")
			if err != nil || len(pdf) == 0 {
				t.Fatalf("conversion enfermée : %v", err)
			}
		})
	}
}
