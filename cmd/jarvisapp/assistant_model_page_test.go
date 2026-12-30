package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
)

// Ticket « Assistant avec d'autres modèles » : l'utilisateur choisit le
// modèle de l'assistant.

type countingModel struct {
	mu    sync.Mutex
	calls int
	text  string
}

func (m *countingModel) Run(context.Context, assistant.Request) (assistant.Reply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return assistant.Reply{Text: m.text}, nil
}

func (m *countingModel) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func newModelChoiceServer(t *testing.T, localLabel string) (*Server, *assistant.Service, *countingModel, *countingModel) {
	t.Helper()
	s, svc, _ := newAssistantServer(t, nil)
	claude, local := &countingModel{text: "par Claude"}, &countingModel{text: "en local"}
	svc.Settings = assistant.NewFakeSettingsStore()
	svc.Models = []assistant.ModelOption{
		{ID: assistant.ModelClaude, Label: "Claude", Runner: claude},
		{ID: assistant.ModelLocalDocuments, Label: localLabel, Local: true, Runner: local},
	}
	svc.DefaultModel = assistant.ModelClaude
	return s, svc, claude, local
}

func TestAssistant_ModelSettingsListsOptions(t *testing.T) {
	s, _, _, _ := newModelChoiceServer(t, "qwen3-8b · local")
	body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	for _, want := range []string{
		`action="/assistant/settings/model"`,
		`name="model" value="claude" checked`,
		`name="model" value="local-documents"`,
		"qwen3-8b · local",
		"rien ne sort de la machine",
		"API d'Anthropic",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	if strings.Contains(body, `value="local-documents" checked`) {
		t.Error("le modèle local est coché alors que Claude est en vigueur")
	}
}

func TestAssistant_SetModel(t *testing.T) {
	s, svc, claude, local := newModelChoiceServer(t, "qwen3-8b · local")
	rec := do(s, http.MethodPost, "/assistant/settings/model", url.Values{"model": {"local-documents"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/assistant/settings" {
		t.Fatalf("POST = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	if !strings.Contains(body, `value="local-documents" checked`) {
		t.Error("le choix n'est pas coché")
	}
	if body := do(s, http.MethodGet, "/assistant", nil).Body.String(); !strings.Contains(body, "un modèle local") {
		t.Error("la présentation ne dit pas que le modèle est local")
	}
	rec = do(s, http.MethodPost, "/assistant", url.Values{"text": {"bonjour"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d", rec.Code)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
}

func TestAssistant_SetModelUnknownIs400(t *testing.T) {
	s, _, _, _ := newModelChoiceServer(t, "qwen3-8b · local")
	rec := do(s, http.MethodPost, "/assistant/settings/model", url.Values{"model": {"gpt"}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "modèle inconnu") {
		t.Errorf("POST inconnu = %d, %.300q", rec.Code, rec.Body.String())
	}
}

func TestAssistant_ReplyShowsModel(t *testing.T) {
	s, svc, _, _ := newModelChoiceServer(t, "<b>qwen</b> · local")
	if rec := do(s, http.MethodPost, "/assistant/settings/model", url.Values{"model": {"local-documents"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d", rec.Code)
	}
	rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {"bonjour"}})
	path := rec.Header().Get("Location")
	svc.Wait()
	body := do(s, http.MethodGet, path, nil).Body.String()
	if !strings.Contains(body, "&lt;b&gt;qwen&lt;/b&gt; · local") || strings.Contains(body, "<b>qwen</b>") {
		t.Errorf("modèle sous la réponse absent ou non échappé : %.2000q", body)
	}
}

func TestAssistant_SingleModelHidesChoice(t *testing.T) {
	s, svc, _ := newAssistantServer(t, nil)
	svc.Models = []assistant.ModelOption{{ID: assistant.ModelLocalDocuments, Label: "qwen3-8b · local", Local: true, Runner: &countingModel{text: "x"}}}
	if body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String(); strings.Contains(body, `action="/assistant/settings/model"`) {
		t.Error("choix proposé avec une seule option")
	}
	body := do(s, http.MethodGet, "/assistant", nil).Body.String()
	if !strings.Contains(body, "qwen3-8b · local") || !strings.Contains(body, "rien ne sort de la machine") {
		t.Error("le modèle unique n'est pas présenté")
	}
	if strings.Contains(body, "L'assistant est Claude") {
		t.Error("la page présente Claude alors que seul le local est proposé")
	}
}
