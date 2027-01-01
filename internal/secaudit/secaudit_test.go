package secaudit

import (
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func TestNormalize(t *testing.T) {
	long := strings.Repeat("é", 5000)
	r := Normalize(Report{Summary: " ok ", Findings: []Finding{
		{ID: "b-basse", Title: "basse", Severity: "basse"},
		{ID: "Injection de Commande à l'Import", Title: "injection", Severity: "Critique", File: "a.go", Line: 3, Description: long, Fix: long},
		{ID: "inconnue", Title: "x", Severity: "énorme"},
		{ID: "  !!! ", Title: "sans id", Severity: "haute"},
		{ID: "sans-titre", Title: "   ", Severity: "haute"},
		{ID: "a-moyenne", Title: "moyenne\nsur deux lignes", Severity: "moyenne"},
		{ID: "a-moyenne", Title: "doublon", Severity: "haute"},
		{ID: "z-haute", Title: strings.Repeat("t", 300), Severity: "haute", Line: -2},
	}})
	var ids []string
	for _, f := range r.Findings {
		ids = append(ids, f.ID)
	}
	want := "injection-de-commande-a-l-import,z-haute,a-moyenne,b-basse"
	if strings.Join(ids, ",") != want {
		t.Fatalf("ids = %v, want %s", ids, want)
	}
	crit := r.Findings[0]
	if crit.Severity != SevCritical || len([]rune(crit.Description)) != MaxTextLen || len([]rune(crit.Fix)) != MaxTextLen {
		t.Errorf("critique = %+v", crit.Severity)
	}
	if len(crit.ID) > MaxIDLen {
		t.Errorf("id trop long : %q", crit.ID)
	}
	if h := r.Findings[1]; len([]rune(h.Title)) != MaxTitleLen || h.Line != 0 {
		t.Errorf("haute = %d runes, line %d", len([]rune(h.Title)), h.Line)
	}
	if m := r.Findings[2]; m.Title != "moyenne sur deux lignes" {
		t.Errorf("titre = %q", m.Title)
	}
	if r.Summary != "ok" {
		t.Errorf("summary = %q", r.Summary)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"XSS dans les notes":        "xss-dans-les-notes",
		"--déjà--vu--":              "deja-vu",
		strings.Repeat("ab-", 30):   "ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-ab-a",
		strings.Repeat("abc-", 30):  "abc-abc-abc-abc-abc-abc-abc-abc-abc-abc",
		"Mongo $where (injection)!": "mongo-where-injection",
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeyAndProposal(t *testing.T) {
	f := Finding{ID: "xss-notes", Title: "XSS dans les notes", Severity: SevHigh, File: "cmd/x.go", Line: 12, Description: "Le titre n'est pas échappé.", Fix: "Échapper."}
	if Key(f) != "Sécu xss-notes" {
		t.Errorf("Key = %q", Key(f))
	}
	p := Proposal(f)
	if p.Key != "Sécu xss-notes" || p.Title != "Sécu xss-notes — XSS dans les notes [haute]" || p.Origin != "l'agent sécurité" || p.Kind != tickets.KindSecurity {
		t.Errorf("proposal = %+v", p)
	}
	for _, want := range []string{"Le titre n'est pas échappé.", "cmd/x.go:12", "Échapper.", "haute"} {
		if !strings.Contains(p.Need, want) {
			t.Errorf("need lacks %q: %s", want, p.Need)
		}
	}
	for _, want := range []string{"corrigée", "test", "go test ./..."} {
		if !strings.Contains(p.Acceptance, want) {
			t.Errorf("acceptance lacks %q", want)
		}
	}
	if keyOf(p.Title) != p.Key {
		t.Errorf("keyOf = %q", keyOf(p.Title))
	}
	if (Finding{File: "a.go"}).Location() != "a.go" || (Finding{}).Location() != "" {
		t.Error("Location")
	}
}

func TestSeverityAtLeast(t *testing.T) {
	if !SevCritical.AtLeast(SevMedium) || !SevMedium.AtLeast(SevMedium) || SevLow.AtLeast(SevMedium) || Severity("x").AtLeast(SevLow) {
		t.Error("AtLeast")
	}
}
