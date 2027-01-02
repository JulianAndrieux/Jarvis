package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/appmap"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

// Onglet Carte (option features.AppMap) : la carte de Jarvis, lue dans le
// vrai dépôt (../..). L'empreinte git est remplacée : les tests tournent
// aussi dans un export sans .git.

func fixedFingerprint(fp string) func(context.Context, string) (string, error) {
	return func(context.Context, string) (string, error) { return fp, nil }
}

func turnAppMapOn(t *testing.T, s *Server) {
	t.Helper()
	s.Features = openFeatures("")
	if err := s.Features.Set(features.AppMap, true); err != nil {
		t.Fatal(err)
	}
}

func newAppMapServer(t *testing.T) *Server {
	t.Helper()
	s := spacesServer(t)
	s.ModuleDir = "../.."
	s.appMap.fingerprint = fixedFingerprint("v1")
	turnAppMapOn(t, s)
	return s
}

func TestAppMap_OffByDefault(t *testing.T) {
	s := newAppMapServer(t)
	if !strings.Contains(get(t, s, "/admin/features").Body.String(), `href="/admin/map"`) {
		t.Error("lien Carte absent, option allumée")
	}
	s.Features = openFeatures("") // état de départ : tout est éteint
	for _, p := range []string{"/admin/map", "/admin/map/data", "/admin/map?focus=internal/features"} {
		if rec := get(t, s, p); rec.Code != http.StatusNotFound {
			t.Errorf("%s : code %d, veut 404", p, rec.Code)
		}
	}
	if strings.Contains(get(t, s, "/admin/features").Body.String(), `href="/admin/map"`) {
		t.Error("lien Carte affiché, option éteinte")
	}
	if s.appMap.m != nil {
		t.Error("carte construite alors que l'option est éteinte")
	}
}

func TestAppMap_Page(t *testing.T) {
	s := newAppMapServer(t)
	rec := get(t, s, "/admin/map")
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`href="/admin/map" class="active"`, "Carte", "/admin/features", "featureRoutes", "internal/features",
		"Options d&#39;activation", "jobs", "Carte de l&#39;application", "Allumée", "Anthropic",
		`hx-get="/admin/map/data"`, `href="/admin/map?focus=internal/features"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	if strings.Contains(body, "Avertissements") {
		t.Error("avertissements sur le vrai dépôt")
	}
}

func TestAppMap_Focus(t *testing.T) {
	s := newAppMapServer(t)
	rec := get(t, s, "/admin/map?focus=internal/features")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "Importé par") || !strings.Contains(body, "?focus=cmd/jarvisapp") || !strings.Contains(body, "/admin/features") {
		t.Errorf("fiche de internal/features : code %d", rec.Code)
	}
	for _, q := range []string{"inconnu", "%3Cscript%3Ealert(1)%3C/script%3E"} {
		rec := get(t, s, "/admin/map?focus="+q)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "Paquet inconnu") {
			t.Errorf("focus=%s : code %d", q, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<script>") {
			t.Errorf("focus=%s : texte non échappé", q)
		}
	}
}

func TestAppMap_Data(t *testing.T) {
	s := newAppMapServer(t)
	s.DBSizers = []sysmon.DBSizer{sysmon.FakeSizer{Result: sysmon.ServerSizes{
		Server: sysmon.DBServer{Name: "Local"},
		Collections: []sysmon.CollectionSize{
			{Name: "jobs", Count: 42, Storage: 2 << 20},
			{Name: "orphan", Count: 1},
			{Name: "accounts_users", Count: 3},
			{Name: "4 autres", Count: 9, Others: true},
		},
	}}}
	rec := get(t, s, "/admin/map/data")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	for _, want := range []string{"42", "Collection MongoDB pour les jobs", "orphan", "sans option déclarée", "accounts_", "4 autres", "facture", "total_ttc", "Local"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment sans %q", want)
		}
	}

	s.DBSizers = nil
	rec = get(t, s, "/admin/map/data")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Base non mesurée") || !strings.Contains(rec.Body.String(), "jobs") {
		t.Errorf("sans mesure : code %d", rec.Code)
	}
	s.DBSizers = []sysmon.DBSizer{sysmon.FakeSizer{Result: sysmon.ServerSizes{Server: sysmon.DBServer{Name: "Atlas"}, Err: "connexion <b>refusée</b>"}}}
	body = get(t, s, "/admin/map/data").Body.String()
	if !strings.Contains(body, "Base non mesurée") || !strings.Contains(body, "connexion &lt;b&gt;refusée") {
		t.Error("échec de mesure non signalé ou non échappé")
	}
}

func TestBuildAppMapData(t *testing.T) {
	cols := []appmap.Collection{{Name: "jobs", Flag: "mongo-collection"}, {Name: "notes", Flag: "notes-collection"}, {Name: "accounts_", Flag: "accounts-prefix", Prefix: true}}
	servers := []sysmon.ServerSizes{
		{Server: sysmon.DBServer{Name: "HS"}, Err: "panne"},
		{Server: sysmon.DBServer{Name: "Local"}, Collections: []sysmon.CollectionSize{
			{Name: "notes", Count: 5}, {Name: "zzz", Count: 1}, {Name: "accounts_a", Count: 2}, {Name: "accounts_b", Count: 3},
		}},
	}
	v := buildAppMapData(cols, servers, nil)
	if !v.Measured || v.Server != "Local" {
		t.Fatalf("premier serveur sans erreur attendu : %+v", v)
	}
	var names []string
	for _, r := range v.Rows {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "jobs,notes,accounts_*,zzz" {
		t.Errorf("lignes %v", names)
	}
	if v.Rows[0].Measured || !v.Rows[1].Measured || v.Rows[1].Count != 5 || v.Rows[2].Count != 5 || v.Rows[3].Declared {
		t.Errorf("jointure : %+v", v.Rows)
	}
}

func TestAppMap_OwnerOnly(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	s.ModuleDir = "../.."
	s.appMap.fingerprint = fixedFingerprint("v1")
	turnAppMapOn(t, s)
	member, owner := signIn(t, mgr, "marie@example.test"), signIn(t, mgr, "julian@example.test")
	for _, p := range []string{"/admin/map", "/admin/map/data"} {
		if rec := getAs(s, member, p); rec.Code != http.StatusForbidden {
			t.Errorf("membre %s : code %d", p, rec.Code)
		}
	}
	if rec := getAs(s, owner, "/admin/map"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `href="/admin/map"`) {
		t.Errorf("propriétaire : code %d", rec.Code)
	}
}

func TestAppMap_CacheByFingerprint(t *testing.T) {
	s := newAppMapServer(t)
	fp, builds := "v1", 0
	var fail error
	s.appMap.fingerprint = func(context.Context, string) (string, error) { return fp, nil }
	s.appMap.build = func(dir string) (*appmap.Map, error) {
		builds++
		if fail != nil {
			return nil, fail
		}
		return &appmap.Map{Module: "m", Packages: []appmap.Package{{Path: "internal/x"}}}, nil
	}
	get(t, s, "/admin/map")
	get(t, s, "/admin/map?focus=internal/x")
	if builds != 1 {
		t.Errorf("%d constructions pour une même empreinte, veut 1", builds)
	}
	fp = "v2"
	get(t, s, "/admin/map")
	if builds != 2 {
		t.Errorf("%d constructions après changement d'empreinte, veut 2", builds)
	}
	fp, fail = "v3", errors.New("dépôt <illisible>")
	rec := get(t, s, "/admin/map")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Carte indisponible") || !strings.Contains(rec.Body.String(), "dépôt &lt;illisible&gt;") {
		t.Errorf("échec de construction : code %d", rec.Code)
	}
	get(t, s, "/admin/map")
	if builds != 4 {
		t.Errorf("%d constructions, veut 4 : un échec n'est pas gardé", builds)
	}

	// Sans empreinte (pas de dépôt git) : carte construite à chaque
	// visite, signalée, jamais gardée.
	fail = nil
	s.appMap.fingerprint = func(context.Context, string) (string, error) { return "", errors.New("pas un dépôt git") }
	rec = get(t, s, "/admin/map")
	get(t, s, "/admin/map")
	if builds != 6 || !strings.Contains(rec.Body.String(), "pas un dépôt git") {
		t.Errorf("sans empreinte : %d constructions", builds)
	}
}

func TestDocTypeViews(t *testing.T) {
	v := docTypeViews(doctype.NewDefaultRegistry())
	if len(v) < 2 || v[0].Name > v[1].Name {
		t.Fatalf("types non triés : %+v", v)
	}
	var fac templates.DocTypeView
	for _, d := range v {
		if d.Name == "facture" {
			fac = d
		}
	}
	if fac.Description == "" || len(fac.Fields) != 3 || fac.Fields[2].Name != "TotalTTC" || fac.Fields[2].JSON != "total_ttc" || fac.Fields[2].Type != "float64" || fac.Fields[2].Description == "" {
		t.Errorf("facture : %+v", fac)
	}
	if docTypeViews(nil) != nil {
		t.Error("registre nil : rien")
	}
}
