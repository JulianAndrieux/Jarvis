package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// Ticket « Assistant : recherche et lecture web, sur autorisation par
// question ».

type webRecorder struct {
	mu   sync.Mutex
	reqs []assistant.Request
}

func (m *webRecorder) Run(_ context.Context, req assistant.Request) (assistant.Reply, error) {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	m.mu.Unlock()
	return assistant.Reply{Text: "ok"}, nil
}

func (m *webRecorder) all() []assistant.Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]assistant.Request(nil), m.reqs...)
}

// newWebServer : un assistant dont le modèle (Claude, ou local) peut ou non
// lire le web.
func newWebServer(t *testing.T, web, local bool) (*Server, *assistant.Service, *webapp.FakeStore, *webRecorder) {
	t.Helper()
	s, svc, store := newAttachServer(t, &blockingRunner{}, nil)
	rec := &webRecorder{}
	opt := assistant.ModelOption{ID: assistant.ModelClaude, Label: "Claude", Web: web, Runner: rec}
	if local {
		opt = assistant.ModelOption{ID: assistant.ModelLocalDocuments, Label: "qwen · local", Local: true, Runner: rec}
	}
	svc.Models = []assistant.ModelOption{opt}
	return s, svc, store, rec
}

func localCtx() context.Context {
	return tenancy.WithScope(context.Background(), tenancy.LocalScope())
}

func newConversation(t *testing.T, svc *assistant.Service) string {
	t.Helper()
	c, err := svc.Start(localCtx(), "première")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	return c.ID
}

func TestAssistantPage_WebCheckbox_ShownWhenAvailable(t *testing.T) {
	s, svc, _, _ := newWebServer(t, true, false)
	id := newConversation(t, svc)
	for _, path := range []string{"/assistant", "/assistant/" + id} {
		body := do(s, http.MethodGet, path, nil).Body.String()
		if !strings.Contains(body, `name="web"`) || !strings.Contains(body, "Autoriser le web pour cette question") {
			t.Errorf("%s sans la case du web", path)
		}
		if strings.Contains(body, `name="web" value="1" checked`) {
			t.Errorf("%s : case cochée par défaut", path)
		}
	}
}

func assertWebRefused(t *testing.T, s *Server, svc *assistant.Service, store *webapp.FakeStore, rec *webRecorder) {
	t.Helper()
	id := newConversation(t, svc)
	before := len(rec.all())
	for _, path := range []string{"/assistant", "/assistant/" + id} {
		body := do(s, http.MethodGet, path, nil).Body.String()
		if strings.Contains(body, `name="web"`) {
			t.Errorf("%s : case du web affichée", path)
		}
	}
	res := do(s, http.MethodPost, "/assistant", url.Values{"text": {"x"}, "web": {"1"}})
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "web") {
		t.Errorf("POST /assistant avec web = %d", res.Code)
	}
	if list, _ := svc.List(localCtx()); len(list) != 1 {
		t.Errorf("conversation créée malgré le refus : %d", len(list))
	}
	res = do(s, http.MethodPost, "/assistant/"+id+"/messages", url.Values{"text": {"x"}, "web": {"1"}})
	if res.Code != http.StatusBadRequest {
		t.Errorf("POST messages avec web = %d", res.Code)
	}
	// Multipart avec un fichier : refusé avant tout import.
	res = serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "lis"}, {"web", "1"}},
		[]upload{{"file", "facture.pdf", "%PDF facture"}}))
	if res.Code != http.StatusBadRequest {
		t.Errorf("multipart avec web = %d", res.Code)
	}
	if n := countJobs(t, store); n != 0 {
		t.Errorf("%d document(s) importé(s) pour une question refusée", n)
	}
	svc.Wait()
	if len(rec.all()) != before {
		t.Error("le modèle a été appelé pour une question refusée")
	}
	c, _, _ := svc.Get(localCtx(), id)
	if len(c.Messages) != 2 {
		t.Errorf("question refusée ajoutée : %d messages", len(c.Messages))
	}
}

// --assistant-web=false : l'option Claude n'a pas le web.
func TestAssistantPage_WebCheckbox_HiddenWhenFlagOff(t *testing.T) {
	s, svc, store, rec := newWebServer(t, false, false)
	assertWebRefused(t, s, svc, store, rec)
}

func TestAssistantWeb_LocalModelHidesCheckbox(t *testing.T) {
	s, svc, store, rec := newWebServer(t, false, true)
	assertWebRefused(t, s, svc, store, rec)
}

func TestAssistantWeb_CheckedReachesRunner(t *testing.T) {
	s, svc, _, rec := newWebServer(t, true, false)
	res := serveReq(s, multipartRequest(t, "/assistant", [][2]string{{"text", "Taux BCE ?"}, {"web", "1"}}, nil))
	if res.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d %s", res.Code, res.Body.String())
	}
	svc.Wait()
	reqs := rec.all()
	if len(reqs) != 1 || !reqs[0].Web {
		t.Fatalf("requêtes = %+v", reqs)
	}
	body := do(s, http.MethodGet, res.Header().Get("Location"), nil).Body.String()
	if !strings.Contains(body, "🌐 web autorisé") {
		t.Error("la question ne dit pas que le web était autorisé")
	}
	// Formulaire simple, dans la conversation.
	loc := res.Header().Get("Location")
	if r := do(s, http.MethodPost, loc+"/messages", url.Values{"text": {"et hier ?"}, "web": {"1"}}); r.Code != http.StatusSeeOther {
		t.Fatalf("POST messages = %d", r.Code)
	}
	svc.Wait()
	if reqs := rec.all(); len(reqs) != 2 || !reqs[1].Web {
		t.Errorf("seconde question avec web : %+v", reqs)
	}
}

func TestAssistantWeb_UncheckedReachesRunnerWithoutWeb(t *testing.T) {
	s, svc, _, rec := newWebServer(t, true, false)
	res := do(s, http.MethodPost, "/assistant", url.Values{"text": {"bonjour"}})
	if res.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d", res.Code)
	}
	svc.Wait()
	if reqs := rec.all(); len(reqs) != 1 || reqs[0].Web {
		t.Errorf("requêtes = %+v", reqs)
	}
	if body := do(s, http.MethodGet, res.Header().Get("Location"), nil).Body.String(); strings.Contains(body, "🌐 web autorisé") {
		t.Error("pastille du web sans autorisation")
	}
}

func TestAssistantThread_WebStepsShownProminently(t *testing.T) {
	s, svc, _, _ := newWebServer(t, true, false)
	ctx := localCtx()
	store := svc.Store.For(tenancy.LocalScope())
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if err := store.Create(ctx, assistant.Conversation{ID: "w1", Title: "Web", CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := store.Begin(ctx, "w1", assistant.Message{Role: assistant.RoleUser, Text: "q", Web: true, At: at}, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, "w1", assistant.Message{Role: assistant.RoleAssistant, Text: "r", Web: true, At: at, Steps: []assistant.Step{
		{Tool: "search_notes", Summary: "Notes « x »"},
		{Tool: "WebFetch", Summary: "WebFetch https://ex.com/<script>", Web: true},
		{Tool: "WebFetch", Summary: "WebFetch https://bad.example", Web: true, Failed: true, Error: "404"},
	}}); err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/assistant/w1", nil).Body.String()
	i := strings.Index(body, `assistant-web-steps`)
	if i < 0 {
		t.Fatalf("pas de bloc des étapes web :\n%s", body)
	}
	// Hors d'un <details> replié : aucun <details> ouvert juste avant.
	before := body[:i]
	if strings.Count(before, "<details") > strings.Count(before, "</details>") {
		t.Error("étapes web repliées dans un <details>")
	}
	if !strings.Contains(body, "https://ex.com/&lt;script&gt;") || strings.Contains(body, "https://ex.com/<script>") {
		t.Error("adresse non échappée")
	}
	if strings.Contains(body, `href="https://ex.com`) || strings.Contains(body, `href="https://bad.example`) {
		t.Error("adresse web cliquable")
	}
	if !strings.Contains(body, "⚠") || !strings.Contains(body, "404") {
		t.Error("échec d'une page web non affiché")
	}
}
