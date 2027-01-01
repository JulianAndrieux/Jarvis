package projectinfo

// Norme (ticket Audit 18, QUA-06) : CLAUDE.md sert de contexte aux agents
// et reste court — contexte, contraintes, exceptions, règles en vigueur.
// L'historique des jalons vit dans docs/jalons.md.

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	claudeMDMaxLines       = 700
	claudeMDEntryMaxLines  = 12
	claudeMDMissingMessage = "déplace le détail des jalons dans docs/jalons.md, garde ici les règles en vigueur (ticket Audit 18, QUA-06)"
)

func TestClaudeMD_StaysShort(t *testing.T) {
	doc := readDoc(t, "CLAUDE.md")
	if n := strings.Count(doc, "\n"); n > claudeMDMaxLines {
		t.Errorf("CLAUDE.md fait %d lignes (max %d) : %s", n, claudeMDMaxLines, claudeMDMissingMessage)
	}
}

func TestClaudeMD_MilestoneEntriesAreShort(t *testing.T) {
	d := ParseProjectDoc(readDoc(t, "CLAUDE.md"))
	for _, m := range d.Milestones {
		if n := strings.Count(m.Body, "\n") + 1; n > claudeMDEntryMaxLines {
			t.Errorf("entrée %q de CLAUDE.md : %d lignes (max %d) — mets le détail dans docs/jalons.md", m.Title, n, claudeMDEntryMaxLines)
		}
	}
}

func TestClaudeMD_PointsToDocs(t *testing.T) {
	doc := readDoc(t, "CLAUDE.md")
	for _, ref := range []string{MilestonesPath, architectureDoc, "docs/recette.md"} {
		if !strings.Contains(doc, ref) {
			t.Errorf("CLAUDE.md ne renvoie pas vers %s", ref)
		}
	}
}

func TestClaudeMD_KeepsRulesInForce(t *testing.T) {
	doc := readDoc(t, "CLAUDE.md")
	have := map[string]bool{}
	for _, h := range h2(doc) {
		have[strings.TrimPrefix(h, "## ")] = true
	}
	for _, want := range []string{
		"Contexte",
		"Contraintes non négociables",
		"Architecture (3 étages strictement séparés, testables isolément)",
		"Non-goals",
		"Process de travail",
		"Décisions et règles en vigueur",
		"État des jalons",
		"Décisions tranchées",
		"Décisions en attente",
	} {
		if !have[want] {
			t.Errorf("CLAUDE.md : section « ## %s » manquante", want)
		}
	}
	seen := map[int]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  (\d+)\. \*\*`).FindAllStringSubmatch(section(doc, "## Contraintes non négociables"), -1) {
		n, _ := strconv.Atoi(m[1])
		seen[n] = true
	}
	for i := 1; i <= 12; i++ {
		if !seen[i] {
			t.Errorf("CLAUDE.md : exception n° %d introuvable dans les contraintes", i)
		}
	}
}

func TestJalonsDoc_HoldsHistory(t *testing.T) {
	doc := readDoc(t, MilestonesPath)
	if section(doc, "## "+milestonesSection) == "" {
		t.Fatalf("%s : section « ## %s » manquante (la page Architecture la lit)", MilestonesPath, milestonesSection)
	}
	for _, want := range []string{"Jalon 1 —", "Jalon 58 —"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s ne contient pas %q", MilestonesPath, want)
		}
	}
	if n := len(ParseProjectDoc(doc).Milestones); n < 25 {
		t.Errorf("%s : seulement %d jalons", MilestonesPath, n)
	}
}

func TestClaudeMD_NoHistoryLeftBehind(t *testing.T) {
	doc := readDoc(t, "CLAUDE.md")
	for _, old := range []string{"- **Jalon 1 —", "## Atelier de code"} {
		if strings.Contains(doc, old) {
			t.Errorf("CLAUDE.md contient encore %q : %s", old, claudeMDMissingMessage)
		}
	}
}
