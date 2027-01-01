package templates

import (
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// Ticket « Sécu deploy-export-lien-symbolique-hors-commi » : la page de
// revue signale un lien symbolique versionné comme fichier sensible.
func TestTicketSensitiveFiles_Symlink(t *testing.T) {
	const link, plain = "internal/webapp/zz_templ.go", "internal/webapp/a.go"
	diff := "diff --git a/" + plain + " b/" + plain + "\n--- a/" + plain + "\n+++ b/" + plain + "\n@@ -1 +1 @@\n+x\n" +
		"diff --git a/" + link + " b/" + link + "\nnew file mode 120000\nindex 0000000..1234567\n--- /dev/null\n+++ b/" + link + "\n@@ -0,0 +1 @@\n+/tmp/payload.go\n"
	tk := tickets.Ticket{Diff: diff, ChangedFiles: []string{plain, link}}
	if got := ticketSensitiveFiles(tk); got != link {
		t.Errorf("ticketSensitiveFiles() = %q, want %q", got, link)
	}
	for _, f := range ticketDiffFiles(tk) {
		if want := f.Path == link; f.Sensitive != want {
			t.Errorf("%s: Sensitive = %v, want %v", f.Path, f.Sensitive, want)
		}
	}
}
