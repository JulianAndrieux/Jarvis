package appmap

import (
	"strings"
	"testing"
)

// Garde anti-dérive : la carte du vrai dépôt. Si ce test échoue, une
// source lue par internal/appmap a changé de forme — adapter parse.go
// (routes, flags) ou markdown.go (titres de la doc d'architecture).
func TestBuild_RealRepository(t *testing.T) {
	m, err := Build("../..")
	if err != nil {
		t.Fatalf("Build du dépôt : %v", err)
	}
	t.Logf("%d paquets, %d routes, %d collections, %d flux", len(m.Packages), len(m.Routes), len(m.Collections), len(m.Flows))
	if len(m.Warnings) != 0 {
		t.Errorf("avertissements sur le dépôt (sources renommées ?) :\n%s", strings.Join(m.Warnings, "\n"))
	}
	if p, ok := m.Package("internal/features"); !ok || p.Role == "" || p.Domain == "" {
		t.Errorf("internal/features absent ou sans rôle (section « ## Paquets » de %s) : %+v", DocPath, p)
	}
	if p, ok := m.Package("internal/appmap"); !ok || p.Role == "" {
		t.Errorf("internal/appmap doit se décrire dans %s : %+v", DocPath, p)
	}
	if r, ok := route(m, "GET", "/admin/features"); !ok || r.Group != "featureRoutes" || r.Handler != "handleFeatures" {
		t.Errorf("GET /admin/features : %+v — forme des routes de cmd/jarvisapp changée ? (parseRoutes)", r)
	}
	if rs := m.RoutesUsing("internal/features"); len(rs) == 0 {
		t.Error("aucun écran n'utiliserait internal/features (imports par fichier)")
	}
	found := false
	for _, c := range m.Collections {
		found = found || (c.Name == "jobs" && c.Flag == "mongo-collection")
	}
	if !found {
		t.Errorf("collection jobs absente (cmd/jarvisapp/flags.go, parseCollections) : %+v", m.Collections)
	}
	if len(m.Flows) < 12 {
		t.Errorf("%d flux sortants, veut au moins 12 (tableau « ## Contraintes et flux de données sortants »)", len(m.Flows))
	}
}
