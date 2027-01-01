package agent

import (
	"os"
	"strings"
	"testing"
)

// Le vrai CLAUDE.md (ticket Audit 18) : le contexte donné aux agents
// garde les contraintes, jamais l'historique des jalons.
func TestProjectBrief_RealClaudeMD(t *testing.T) {
	src, err := os.ReadFile("../../CLAUDE.md")
	if err != nil {
		t.Skip("CLAUDE.md absent :", err)
	}
	brief := ProjectBrief(string(src), 0)
	if !strings.Contains(brief, "Contraintes non négociables") {
		t.Error("brief lacks the constraints")
	}
	for _, bad := range []string{"## État des jalons", "Jalon 1 —"} {
		if strings.Contains(brief, bad) {
			t.Errorf("brief contains %q", bad)
		}
	}
	if len(brief) > 60000 {
		t.Errorf("brief = %d characters, want at most 60000", len(brief))
	}
}

// Le contexte donné au modèle : le début de CLAUDE.md (contexte,
// contraintes, architecture), pas l'historique des jalons — des
// centaines de lignes qui ne tiendraient pas dans 8192 jetons.
func TestProjectBrief_StopsBeforeMilestoneHistoryAndIsBounded(t *testing.T) {
	doc := "# Jarvis\n\n## Contraintes non négociables\n- TDD strict\n\n## État des jalons\n- Jalon 1 ...\n"
	brief := ProjectBrief(doc, 1000)
	if !strings.Contains(brief, "TDD strict") || strings.Contains(brief, "Jalon 1") {
		t.Errorf("brief = %q", brief)
	}
	long := "# X\n" + strings.Repeat("ligne de contexte\n", 500)
	if got := ProjectBrief(long, 1000); len(got) > 1100 {
		t.Errorf("brief length = %d, want it bounded near 1000", len(got))
	}
}
