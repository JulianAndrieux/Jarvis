package tickets

import "testing"

// Les filtres de la page Tickets listent AllStatuses : un statut ajouté
// plus tard mais oublié ici serait introuvable par filtre.
func TestAllStatuses_CoversEveryStatusOnce(t *testing.T) {
	seen := map[Status]bool{}
	for _, s := range AllStatuses {
		if seen[s] {
			t.Errorf("status %q listed twice", s)
		}
		seen[s] = true
	}
	known := map[Status]bool{}
	for from, tos := range transitions {
		known[from] = true
		for _, to := range tos {
			known[to] = true
		}
	}
	for s := range known {
		if !seen[s] {
			t.Errorf("status %q missing from AllStatuses", s)
		}
	}
	if len(AllStatuses) != 13 {
		t.Errorf("AllStatuses has %d statuses, want 13", len(AllStatuses))
	}
}

func TestParseStatus(t *testing.T) {
	for in, want := range map[string]Status{"echec": Failed, "deploye": Deployed, "brouillon": Draft} {
		if got, ok := ParseStatus(in); !ok || got != want {
			t.Errorf("ParseStatus(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "all", "xyz", "ECHEC"} {
		if got, ok := ParseStatus(in); ok || got != "" {
			t.Errorf("ParseStatus(%q) = %q, %v; want none", in, got, ok)
		}
	}
}
