package main

import (
	"flag"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/features"
)

func featuresServer(t *testing.T) *Server {
	t.Helper()
	s := spacesServer(t)
	fs, err := features.Open(filepath.Join(t.TempDir(), "features.json"), []features.Feature{
		{ID: "essai", Name: "Essai <script>", Description: "Pour le test.", Since: "02/01/2027"}})
	if err != nil {
		t.Fatal(err)
	}
	s.Features = fs
	return s
}

func TestFeaturesPage_TurnOnThenOff(t *testing.T) {
	s := featuresServer(t)
	body := page(t, s, "/admin/features")
	host, _ := os.Hostname()
	for _, want := range []string{`href="/admin/features" class="active"`, "Essai &lt;script&gt;", "Éteinte", `name="on" value="true"`, host} {
		if !strings.Contains(body, want) {
			t.Errorf("page éteinte : il manque %q", want)
		}
	}
	// Deux fois le même état : pas une bascule.
	for range 2 {
		rec := do(s, http.MethodPost, "/admin/features/essai", url.Values{"on": {"true"}})
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/features" {
			t.Fatalf("allumer : %d %q", rec.Code, rec.Header().Get("Location"))
		}
		if !s.Features.Enabled("essai") {
			t.Fatal("toujours éteinte")
		}
	}
	if body := page(t, s, "/admin/features"); !strings.Contains(body, "Allumée") || !strings.Contains(body, `name="on" value="false"`) {
		t.Error("la page ne montre pas l'état allumé")
	}
	do(s, http.MethodPost, "/admin/features/essai", url.Values{"on": {"false"}})
	if s.Features.Enabled("essai") {
		t.Error("toujours allumée")
	}
}

func TestFeatureSet_Refusals(t *testing.T) {
	s := featuresServer(t)
	if rec := do(s, http.MethodPost, "/admin/features/inconnue", url.Values{"on": {"true"}}); rec.Code != http.StatusNotFound {
		t.Errorf("inconnue : %d", rec.Code)
	}
	if rec := do(s, http.MethodPost, "/admin/features/essai", url.Values{}); rec.Code != http.StatusBadRequest {
		t.Errorf("sans état : %d", rec.Code)
	}
	if s.Features.Enabled("essai") {
		t.Error("allumée par une requête refusée")
	}
}

func TestFeatures_OwnerOnlyAndEmptyPage(t *testing.T) {
	s, mgr, _ := newAuthServer(t) // sans service : rien à montrer, pas de panique
	if rec := getAs(s, signIn(t, mgr, "marie@example.test"), "/admin/features"); rec.Code != http.StatusForbidden {
		t.Errorf("membre : %d, veut 403", rec.Code)
	}
	rec := getAs(s, signIn(t, mgr, "julian@example.test"), "/admin/features")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Aucune fonctionnalité en attente") {
		t.Errorf("propriétaire : %d", rec.Code)
	}
}

// Une instance de contrôle ne lit ni n'écrit les réglages réels.
func TestCheckInstances_DoNotTouchFeatures(t *testing.T) {
	if v, ok := withCheckIsolation(checkTarget{}, map[string]string{})["features-file"]; !ok || v != "" {
		t.Errorf("features-file = %q, %v ; attendu vide", v, ok)
	}
}

// onByDefaultBeforeRule : les options booléennes allumées par défaut avant
// la règle forte du 02/01/2027. Cette liste ne grandit pas.
var onByDefaultBeforeRule = strings.Fields(`
	agent-dev agent-review assistant assistant-local assistant-schedules assistant-web
	audit-tickets backup changeset-auto-commit collect db-sync deploy
	monitor notifications polymarket security-audit tailnet-only ticket-auto-push
	ticket-autopilot visual-review
`)

// Norme (règle forte de CLAUDE.md) : toute nouvelle fonctionnalité est
// éteinte par défaut.
func TestNewBoolFlags_AreOffByDefault(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	registerFlags(fs)
	fs.VisitAll(func(f *flag.Flag) {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		if ok && b.IsBoolFlag() && f.DefValue == "true" && !slices.Contains(onByDefaultBeforeRule, f.Name) {
			t.Errorf("--%s est allumée par défaut : une nouvelle fonctionnalité se déclare dans internal/features (éteinte, allumée sur le test puis en prod) ; ne pas l'ajouter à onByDefaultBeforeRule", f.Name)
		}
	})
}
