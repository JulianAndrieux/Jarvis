package projectinfo

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

const sampleAudit = `# Audit

## Sécurité

### SEC-01 — Hôte non contrôlé
**Gravité** : haute
**Emplacement** : ` + "`a.go`" + `
**Constat** : rien ne vérifie l'hôte.
**Recommandation** : refuser les hôtes inconnus.

### SEC-02 — En-têtes absents
**Gravité** : moyenne
**Emplacement** : ` + "`b.go`" + `
**Constat** : pas d'en-têtes.
**Recommandation** : les poser.

## Qualité

### QUA-03 — Goroutines
**Gravité** : faible
**Emplacement** : ` + "`c.go`" + `
**Constat** : pas d'arrêt.
**Recommandation** : un contexte.

## Plan de remédiation

Chaque ligne est un titre de ticket.

**Vague 1 — immédiat**

1. *Refuser les hôtes inconnus* — SEC-01. Critères : tout
   hôte hors liste → 421 ; norme sur les routes.

**Vague 2 — fond**

2. *Serveur avec délais* — SEC-02 et QUA-03.
3. *CSP complète* (scripts sortis) — suite de SEC-02.

## Annexes

### A. Rien
`

func TestParseAuditPlan_Sample(t *testing.T) {
	got, err := ParseAuditPlan(sampleAudit)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d items, want 3: %+v", len(got), got)
	}
	first := got[0]
	if first.Number != 1 || first.Key != "Audit 01" || first.Title != "Audit 01 — Refuser les hôtes inconnus [SEC-01]" {
		t.Errorf("first = %+v", first)
	}
	if !reflect.DeepEqual(first.IDs, []string{"SEC-01"}) || first.Wave != "Vague 1 — immédiat" {
		t.Errorf("first IDs/wave = %v %q", first.IDs, first.Wave)
	}
	if !reflect.DeepEqual(first.Criteria, []string{"tout hôte hors liste → 421", "norme sur les routes"}) {
		t.Errorf("criteria = %q", first.Criteria)
	}
	for _, want := range []string{"point 1", "Vague 1 — immédiat", "SEC-01", "### SEC-01 — Hôte non contrôlé", "**Recommandation** : refuser les hôtes inconnus."} {
		if !strings.Contains(first.Need, want) {
			t.Errorf("need lacks %q:\n%s", want, first.Need)
		}
	}
	if strings.Contains(first.Need, "SEC-02 — En-têtes") {
		t.Errorf("need of item 1 contains another finding:\n%s", first.Need)
	}
	lines := strings.Split(first.Acceptance, "\n")
	if len(lines) != 5 || lines[0] != "tout hôte hors liste → 421" || lines[1] != "norme sur les routes" ||
		!strings.Contains(lines[2], "TDD") || !strings.Contains(lines[3], "docs_norm_test.go") || !strings.Contains(lines[4], "CLAUDE.md") ||
		!strings.Contains(lines[4], "docs/jalons.md") || !strings.Contains(lines[4], "État des jalons") {
		t.Errorf("acceptance = %q", lines)
	}
	// Retirer une section casserait la norme (nombre minimum de constats)
	// et les tickets d'audit suivants : on marque « (corrigé) », on ne
	// retire rien, et la ligne du plan reste.
	if !strings.Contains(lines[3], "(corrigé)") || !strings.Contains(lines[3], "ne pas retirer") || !strings.Contains(lines[3], "plan de remédiation") {
		t.Errorf("criterion on the audit doc = %q", lines[3])
	}

	second := got[1]
	if !reflect.DeepEqual(second.IDs, []string{"SEC-02", "QUA-03"}) || second.Wave != "Vague 2 — fond" || len(second.Criteria) != 0 {
		t.Errorf("second = %+v", second)
	}
	if !strings.Contains(second.Need, "### QUA-03 — Goroutines") || !strings.Contains(second.Need, "**Constat** : pas d'en-têtes.") {
		t.Errorf("second need:\n%s", second.Need)
	}
	if !strings.Contains(second.Title, "[SEC-02, QUA-03]") {
		t.Errorf("second title = %q", second.Title)
	}
	third := got[2]
	if third.Title != "Audit 03 — CSP complète (scripts sortis) [SEC-02]" {
		t.Errorf("third title = %q", third.Title)
	}
	if strings.Contains(third.Need, "Rien") {
		t.Errorf("annexes leaked into need:\n%s", third.Need)
	}
}

func TestParseAuditPlan_MissingFindingIsSaid(t *testing.T) {
	doc := "## Plan de remédiation\n\n1. *Réparer* — QUA-01.\n"
	got, err := ParseAuditPlan(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0].Need, "QUA-01 : section retirée du document") || !strings.Contains(got[0].Need, "reste à faire") {
		t.Errorf("got = %+v", got)
	}
	// Ne pas pousser l'agent à conclure qu'il n'y a rien à faire.
	if strings.Contains(got[0].Need, "déjà corrigé") {
		t.Errorf("need suggests nothing to do:\n%s", got[0].Need)
	}
}

func TestParseAuditPlan_Errors(t *testing.T) {
	for name, doc := range map[string]string{
		"no section": "# Audit\n\n## Sécurité\n",
		"no item":    "## Plan de remédiation\n\nRien.\n\n## Annexes\n",
		"duplicate":  "## Plan de remédiation\n\n1. *A* — SEC-01.\n1. *B* — SEC-02.\n",
		"empty":      "## Plan de remédiation\n\n1. *  * — SEC-01.\n",
	} {
		if _, err := ParseAuditPlan(doc); err == nil {
			t.Errorf("%s: error = nil", name)
		}
	}
}

// Le vrai document : une édition qui casserait le parseur créerait des
// tickets faux au démarrage.
func TestParseAuditPlan_RealDoc(t *testing.T) {
	b, err := os.ReadFile("../../docs/audit-securite-qualite.md")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseAuditPlan(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 20 {
		t.Fatalf("%d items, want 20", len(got))
	}
	for i, it := range got {
		if it.Number != i+1 {
			t.Errorf("item %d numbered %d", i+1, it.Number)
		}
		// Un constat déjà traité par un ticket d'audit peut avoir quitté le
		// document : seul ce qui y est encore doit être recopié.
		for _, id := range it.IDs {
			if strings.Contains(string(b), "\n### "+id+" — ") && !strings.Contains(it.Need, "### "+id+" — ") {
				t.Errorf("item %d need lacks the body of %s:\n%s", it.Number, id, it.Need)
			}
		}
		if i < 5 && !strings.HasPrefix(it.Wave, "Vague 1") {
			t.Errorf("item %d wave = %q", it.Number, it.Wave)
		}
	}
	if !reflect.DeepEqual(got[0].IDs, []string{"SEC-01"}) || len(got[0].Criteria) == 0 || !strings.Contains(strings.Join(got[0].Criteria, " "), "421") {
		t.Errorf("item 1 = %+v", got[0])
	}
	if !reflect.DeepEqual(got[6].IDs, []string{"SEC-07", "QUA-03"}) {
		t.Errorf("item 7 IDs = %v", got[6].IDs)
	}
	if !reflect.DeepEqual(got[19].IDs, []string{"QUA-10", "QUA-04", "QUA-08"}) || !strings.Contains(got[19].Title, "couverture avec intégration") {
		t.Errorf("item 20 = %+v", got[19])
	}
	if !strings.HasPrefix(got[14].Wave, "Vague 3") {
		t.Errorf("item 15 wave = %q", got[14].Wave)
	}
}
