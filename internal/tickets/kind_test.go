package tickets

import "testing"

func TestParseKind(t *testing.T) {
	for _, k := range AllKinds {
		got, ok := ParseKind(string(k))
		if !ok || got != k {
			t.Errorf("ParseKind(%q) = %q, %v", k, got, ok)
		}
	}
	for _, s := range []string{"", "xyz", "Audit"} {
		if _, ok := ParseKind(s); ok {
			t.Errorf("ParseKind(%q) ok = true, want false", s)
		}
	}
}

func TestKindLabel(t *testing.T) {
	for k, want := range map[Kind]string{
		KindErgonomics: "Ergonomie",
		KindFeature:    "Fonctionnalité",
		KindBug:        "Bug",
		KindAudit:      "Audit",
		KindSecurity:   "Sécurité",
		KindOther:      "Autre",
		Kind(""):       "Non classé",
	} {
		if got := k.Label(); got != want {
			t.Errorf("%q.Label() = %q, want %q", k, got, want)
		}
	}
}

func TestEffectiveKind(t *testing.T) {
	for _, c := range []struct {
		t    Ticket
		want Kind
	}{
		{Ticket{Kind: KindBug, Title: "Audit 03 — x"}, KindBug},
		{Ticket{Title: "Audit 18 — CLAUDE.md court"}, KindAudit},
		{Ticket{Title: "Sécu mail-config — …"}, KindSecurity},
		{Ticket{Title: "Auditer les logs"}, ""},
		{Ticket{Title: "Filtre par date"}, ""},
	} {
		if got := c.t.EffectiveKind(); got != c.want {
			t.Errorf("EffectiveKind(%q, %q) = %q, want %q", c.t.Title, c.t.Kind, got, c.want)
		}
	}
}
