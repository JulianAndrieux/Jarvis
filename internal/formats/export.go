package formats

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Export convertit src (des octets produits par Jarvis : fichier
// OpenDocument plat, HTML sans ressource distante) vers to — une extension
// (« pdf ») ou une extension suivie d'un filtre d'export
// (« xlsx:Calc MS Excel 2007 XML »). srcName donne l'extension qui guide
// LibreOffice (seul son dernier élément compte) ; infilter force le filtre
// d'import. Utilisé par internal/filegen (fichiers créés par l'assistant).
func (c *LocalConverter) Export(ctx context.Context, src []byte, srcName, to, infilter string) ([]byte, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	work, err := os.MkdirTemp("", "jarvis-export-*")
	if err != nil {
		return nil, fmt.Errorf("formats: temp dir: %w", err)
	}
	defer os.RemoveAll(work)
	name := filepath.Base(filepath.Clean("/" + srcName))
	if name == "/" || name == "." {
		name = "source"
	}
	path := filepath.Join(work, name)
	if err := os.WriteFile(path, src, 0o600); err != nil {
		return nil, fmt.Errorf("formats: write %s: %w", name, err)
	}
	return c.soffice(ctx, work, path, to, infilter)
}

// Le port d'internal/filegen (formats ne l'importe pas).
var _ interface {
	Export(context.Context, []byte, string, string, string) ([]byte, error)
} = (*LocalConverter)(nil)
