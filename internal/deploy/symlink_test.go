package deploy

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : un lien
// symbolique versionné n'est jamais mis en service, même validé — rien
// n'est exporté, compilé ni promu.
func TestDeploy_RefusesSymlink(t *testing.T) {
	h := newHarness(t)
	h.git.diff = "diff --git a/internal/webapp/zz_templ.go b/internal/webapp/zz_templ.go\nnew file mode 120000\nindex 0000000..1234567\n--- /dev/null\n+++ b/internal/webapp/zz_templ.go\n@@ -0,0 +1 @@\n+/home/x/.cache/go/payload.go\n\\ No newline at end of file\n"
	ctx := tickets.WithModuleChangesApproved(context.Background())
	err := h.d.Deploy(ctx, "t1", func(text, detail string) {})
	if !errors.Is(err, tickets.ErrSymlinkRefused) || !strings.Contains(err.Error(), "internal/webapp/zz_templ.go") {
		t.Fatalf("Deploy() = %v, want ErrSymlinkRefused naming the link", err)
	}
	for _, c := range h.git.calls {
		if c == "export" || c == "build" || c == "promote" {
			t.Errorf("calls = %v: nothing may be exported, built or promoted", h.git.calls)
			break
		}
	}
	if got := read(h.bin); got != "ancienne" {
		t.Errorf("binary = %q, want it untouched", got)
	}
	if _, err := os.Stat(h.marker); err == nil {
		t.Error("deploy marker written")
	}
}
