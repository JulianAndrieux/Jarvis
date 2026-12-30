package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Ticket « Page assistant » : deux onglets — Discussion (la dernière
// conversation, continuable, et de quoi en ouvrir une nouvelle avec Claude
// ou un modèle local) et Paramètres et historique.

// startConv pose une question depuis la page et rend l'identifiant de la
// conversation créée.
func startConv(t *testing.T, s *Server, svc *assistant.Service, form url.Values) string {
	t.Helper()
	rec := do(s, http.MethodPost, "/assistant", form)
	id, ok := strings.CutPrefix(rec.Header().Get("Location"), "/assistant/")
	if rec.Code != http.StatusSeeOther || !ok || id == "" {
		t.Fatalf("POST /assistant = %d, %q : %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	svc.Wait()
	return id
}

// settingsMarkers : ce qui n'appartient qu'à l'onglet Paramètres.
var settingsMarkers = []string{
	`action="/assistant/settings/model"`,
	`action="/assistant/settings"`,
	"Préférences retenues",
	`id="conversations"`,
	"Planifiées",
	"Envoyer à Jarvis</h3>",
}

func tabSelected(body, href string) bool {
	return strings.Contains(body, `href="`+href+`" aria-selected="true"`)
}

func TestAssistantTabs_ChatShowsLatestConversation(t *testing.T) {
	s, svc, _ := newAssistantServer(t, nil)
	startConv(t, s, svc, url.Values{"text": {"Première question ancienne"}})
	time.Sleep(2 * time.Millisecond)
	id2 := startConv(t, s, svc, url.Values{"text": {"Seconde question récente"}})
	body := do(s, http.MethodGet, "/assistant", nil).Body.String()
	if !strings.Contains(body, "Seconde question récente") || !strings.Contains(body, `action="/assistant/`+id2+`/messages"`) {
		t.Errorf("la dernière conversation n'est pas affichée, continuable :\n%s", body)
	}
	if strings.Contains(body, "Première question ancienne") {
		t.Error("l'ancienne conversation est affichée")
	}
	if !strings.Contains(body, `href="/assistant/settings"`) || !tabSelected(body, "/assistant") {
		t.Error("onglets absents, ou Discussion non sélectionné")
	}
}

func TestAssistantTabs_ChatIgnoresScheduledConversations(t *testing.T) {
	s, svc, _ := newAssistantServer(t, nil)
	startConv(t, s, svc, url.Values{"text": {"Question ordinaire"}})
	now := time.Now().Add(time.Hour)
	if err := svc.Store.For(tenancy.LocalScope()).Create(context.Background(), assistant.Conversation{
		ID: "sched1", Title: "Résumé du matin planifié", ScheduleID: "s1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/assistant", nil).Body.String()
	if strings.Contains(body, "Résumé du matin planifié") || !strings.Contains(body, "Question ordinaire") {
		t.Errorf("conversation affichée : la planifiée au lieu de l'ordinaire\n%s", body)
	}
}

func TestAssistantTabs_NoConversationShowsNewForm(t *testing.T) {
	s, _, _ := newAssistantServer(t, nil)
	body := do(s, http.MethodGet, "/assistant", nil).Body.String()
	if !strings.Contains(body, `action="/assistant"`) || !strings.Contains(body, `name="text"`) || strings.Contains(body, "/messages") {
		t.Errorf("formulaire vierge attendu :\n%s", body)
	}
}

func TestAssistantTabs_NewParamShowsNewForm(t *testing.T) {
	s, svc, _, _ := newModelChoiceServer(t, "qwen · local")
	startConv(t, s, svc, url.Values{"text": {"Fil existant"}})
	body := do(s, http.MethodGet, "/assistant?new=local-documents", nil).Body.String()
	if !strings.Contains(body, `action="/assistant"`) || !strings.Contains(body, `<input type="hidden" name="model" value="local-documents"`) {
		t.Errorf("?new=local : formulaire vierge avec le modèle attendu :\n%s", body)
	}
	if strings.Contains(body, "Fil existant") {
		t.Error("?new : le fil est affiché")
	}
	body = do(s, http.MethodGet, "/assistant?new=gpt", nil).Body.String()
	if !strings.Contains(body, `action="/assistant"`) || strings.Contains(body, `type="hidden" name="model"`) {
		t.Error("?new=inconnu : formulaire vierge sans modèle attendu")
	}
	body = do(s, http.MethodGet, "/assistant?new=1", nil).Body.String()
	if !strings.Contains(body, `action="/assistant"`) || strings.Contains(body, "Fil existant") {
		t.Error("?new=1 : formulaire vierge attendu")
	}
}

func TestAssistantTabs_NewButtonsPerModel(t *testing.T) {
	s, _, _, _ := newModelChoiceServer(t, "qwen · local")
	body := do(s, http.MethodGet, "/assistant", nil).Body.String()
	for _, want := range []string{`href="/assistant?new=claude"`, `href="/assistant?new=local-documents"`, "Nouvelle discussion · qwen · local"} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	s, _, _ = newAssistantServer(t, nil)
	body = do(s, http.MethodGet, "/assistant", nil).Body.String()
	if strings.Count(body, `href="/assistant?new=1"`) < 1 || strings.Contains(body, `href="/assistant?new=claude"`) {
		t.Error("un seul modèle : un seul bouton « Nouvelle discussion » attendu")
	}
}

func TestAssistantTabs_StartWithModelUsesIt(t *testing.T) {
	s, svc, claude, local := newModelChoiceServer(t, "qwen <b>local</b>")
	id := startConv(t, s, svc, url.Values{"text": {"bonjour"}, "model": {"local-documents"}})
	if claude.count() != 0 || local.count() != 1 {
		t.Fatalf("appels : claude %d, local %d", claude.count(), local.count())
	}
	body := do(s, http.MethodGet, "/assistant/"+id, nil).Body.String()
	if !strings.Contains(body, "qwen &lt;b&gt;local&lt;/b&gt;") || strings.Contains(body, "<b>local</b>") {
		t.Error("pastille du modèle absente ou non échappée")
	}
	if !strings.Contains(body, "rien ne sort de la machine") {
		t.Error("la pastille ne dit pas que rien ne sort")
	}
	if rec := do(s, http.MethodPost, "/assistant/"+id+"/messages", url.Values{"text": {"encore"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("suite = %d", rec.Code)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 2 {
		t.Errorf("suite : claude %d, local %d", claude.count(), local.count())
	}
}

func TestAssistantTabs_StartUnknownModelIs400(t *testing.T) {
	s, svc, _, _ := newModelChoiceServer(t, "qwen · local")
	rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {"x"}, "model": {"gpt"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "modèle inconnu") {
		t.Errorf("modèle inconnu = %d : %s", rec.Code, rec.Body.String())
	}
	if l, _ := svc.List(localCtx()); len(l) != 0 {
		t.Errorf("conversation créée : %+v", l)
	}
}

func TestAssistantTabs_WebHiddenForLocalConversation(t *testing.T) {
	s, svc, _, _ := newModelChoiceServer(t, "qwen · local")
	svc.Models[0].Web = true
	if body := do(s, http.MethodGet, "/assistant?new=claude", nil).Body.String(); !strings.Contains(body, `name="web"`) {
		t.Fatal("Claude : la case web devrait être proposée")
	}
	if body := do(s, http.MethodGet, "/assistant?new=local-documents", nil).Body.String(); strings.Contains(body, `name="web"`) {
		t.Error("nouvelle discussion locale : case web proposée")
	}
	if rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {"x"}, "model": {"local-documents"}, "web": {"1"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("ouverture locale avec web = %d, veut 400", rec.Code)
	}
	id := startConv(t, s, svc, url.Values{"text": {"x"}, "model": {"local-documents"}})
	for _, path := range []string{"/assistant/" + id, "/assistant"} {
		if body := do(s, http.MethodGet, path, nil).Body.String(); strings.Contains(body, `name="web"`) {
			t.Errorf("%s : case web proposée pour une discussion locale", path)
		}
	}
	if rec := do(s, http.MethodPost, "/assistant/"+id+"/messages", url.Values{"text": {"y"}, "web": {"1"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("suite locale avec web = %d, veut 400", rec.Code)
	}
}

func TestAssistantTabs_SettingsTab(t *testing.T) {
	s, _, _, _ := newScheduleServer(t)
	s.Assistant.Models = []assistant.ModelOption{
		{ID: assistant.ModelClaude, Label: "Claude", Runner: s.Assistant.Runner},
		{ID: assistant.ModelLocalDocuments, Label: "qwen · local", Local: true, Runner: s.Assistant.Runner},
	}
	s.Assistant.Settings = assistant.NewFakeSettingsStore()
	prefs := assistant.NewFakePreferenceStore()
	s.Assistant.Preferences, s.Assistant.Tools.Preferences = prefs, prefs
	s.Assistant.Validation = true

	rec := do(s, http.MethodGet, "/assistant/settings", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assistant/settings = %d", rec.Code)
	}
	for _, want := range settingsMarkers {
		if !strings.Contains(body, want) {
			t.Errorf("onglet Paramètres sans %q", want)
		}
	}
	if !tabSelected(body, "/assistant/settings") {
		t.Error("onglet Paramètres non sélectionné")
	}
	chat := do(s, http.MethodGet, "/assistant", nil).Body.String()
	for _, m := range settingsMarkers {
		if strings.Contains(chat, m) {
			t.Errorf("onglet Discussion contient %q", m)
		}
	}
}

func TestAssistantTabs_SettingsRedirectsAndErrors(t *testing.T) {
	s, svc, _, _ := newModelChoiceServer(t, "qwen · local")
	svc.Validation = true
	if rec := do(s, http.MethodPost, "/assistant/settings", url.Values{"mode": {"validate"}}); rec.Header().Get("Location") != "/assistant/settings" {
		t.Errorf("mode : Location = %q", rec.Header().Get("Location"))
	}
	if rec := do(s, http.MethodPost, "/assistant/settings/model", url.Values{"model": {"local-documents"}}); rec.Header().Get("Location") != "/assistant/settings" {
		t.Errorf("modèle : Location = %q", rec.Header().Get("Location"))
	}
	rec := do(s, http.MethodPost, "/assistant/settings/model", url.Values{"model": {"gpt"}})
	if rec.Code != http.StatusBadRequest || !tabSelected(rec.Body.String(), "/assistant/settings") {
		t.Errorf("modèle inconnu = %d, rendu hors de l'onglet Paramètres", rec.Code)
	}
	rec = do(s, http.MethodPost, "/assistant/settings", url.Values{"mode": {"autre"}})
	if rec.Code != http.StatusBadRequest || !tabSelected(rec.Body.String(), "/assistant/settings") {
		t.Errorf("mode inconnu = %d, rendu hors de l'onglet Paramètres", rec.Code)
	}
	id := startConv(t, s, svc, url.Values{"text": {"x"}})
	if rec := do(s, http.MethodPost, "/assistant/"+id+"/delete", nil); rec.Header().Get("Location") != "/assistant/settings#conversations" {
		t.Errorf("suppression : Location = %q", rec.Header().Get("Location"))
	}

	// Consignes planifiées.
	ss, _, store, _ := newScheduleServer(t)
	rec = do(ss, http.MethodPost, "/assistant/schedules", scheduleForm("Résumé", "daily", "07:30"))
	if rec.Header().Get("Location") != "/assistant/settings#schedules" {
		t.Errorf("création : Location = %q", rec.Header().Get("Location"))
	}
	list, _ := store.For(tenancy.LocalScope()).ListSchedules(context.Background())
	if len(list) != 1 {
		t.Fatalf("consignes = %+v", list)
	}
	sid := list[0].ID
	if rec := do(ss, http.MethodPost, "/assistant/schedules/"+sid, scheduleForm("Résumé 2", "daily", "08:00")); rec.Header().Get("Location") != "/assistant/settings#schedules" {
		t.Errorf("modification : Location = %q", rec.Header().Get("Location"))
	}
	if rec := do(ss, http.MethodPost, "/assistant/schedules/"+sid+"/toggle", nil); rec.Header().Get("Location") != "/assistant/settings#schedules" {
		t.Errorf("activation : Location = %q", rec.Header().Get("Location"))
	}
	rec = do(ss, http.MethodPost, "/assistant/schedules", scheduleForm(" ", "daily", "07:30"))
	if rec.Code != http.StatusBadRequest || !tabSelected(rec.Body.String(), "/assistant/settings") {
		t.Errorf("consigne refusée = %d, rendue hors de l'onglet Paramètres", rec.Code)
	}
	if rec := do(ss, http.MethodPost, "/assistant/schedules/"+sid+"/delete", nil); rec.Header().Get("Location") != "/assistant/settings#schedules" {
		t.Errorf("suppression : Location = %q", rec.Header().Get("Location"))
	}
}

func TestAssistantTabs_SharedDraftOpensNewForm(t *testing.T) {
	s, svc, _ := newAssistantServer(t, nil)
	startConv(t, s, svc, url.Values{"text": {"Fil existant"}})
	body := do(s, http.MethodGet, "/assistant?text=Bonjour", nil).Body.String()
	if !strings.Contains(body, "rien n'a été envoyé") || !strings.Contains(body, "Bonjour</textarea>") {
		t.Errorf("brouillon partagé non pré-rempli :\n%s", body)
	}
	if strings.Contains(body, "Fil existant") {
		t.Error("brouillon partagé : le fil est affiché")
	}
	if l, _ := svc.List(localCtx()); len(l) != 1 {
		t.Errorf("conversations = %d, veut 1", len(l))
	}
}

func TestAssistantTabs_ConversationPageHasTabs(t *testing.T) {
	s, svc, _ := newAssistantServer(t, nil)
	id := startConv(t, s, svc, url.Values{"text": {"x"}})
	body := do(s, http.MethodGet, "/assistant/"+id, nil).Body.String()
	if !tabSelected(body, "/assistant") || !strings.Contains(body, `href="/assistant/settings"`) {
		t.Error("page d'une conversation sans onglets")
	}
	if !strings.Contains(body, `href="/assistant/settings#conversations"`) {
		t.Error("pas de retour vers l'historique")
	}
}
