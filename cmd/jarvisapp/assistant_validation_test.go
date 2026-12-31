package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Ticket « Assistant : valider ses actions avant qu'elles s'appliquent » :
// le réglage, les modifications en attente sous chaque réponse, Valider /
// Annuler, l'onglet Changements et la barre latérale.

// newValidationServer : le changeset avec commit automatique (le défaut de
// production), et l'assistant qui peut retenir ses actions.
func newValidationServer(t *testing.T, script func(ctx context.Context, req assistant.Request) (assistant.Reply, error)) (*Server, *assistant.Service, *notes.Service, *notes.FakeStore) {
	t.Helper()
	s, autre, base := newChangesetServer(t)
	enableAutoCommit(s)
	svc := &assistant.Service{
		Store: assistant.NewFakeStore(), Runner: &scriptedModel{script: script},
		Tools:        &assistant.Toolbox{Notes: s.Notes, Jobs: s.Jobs},
		DefaultScope: tenancy.LocalScope(),
		Settings:     assistant.NewFakeSettingsStore(), Validation: true,
	}
	s.Assistant = svc
	t.Cleanup(svc.Wait)
	return s, svc, autre, base
}

func localPending(t *testing.T, s *Server) []changes.Op {
	t.Helper()
	sc := tenancy.LocalScope()
	ops, err := s.Changeset.Pending(context.Background(), sc.Env, sc.User)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func baseTaskTitles(t *testing.T, base *notes.FakeStore) []string {
	t.Helper()
	tasks, err := base.For(tenancy.LocalScope()).ListTasks(context.Background(), notes.TaskQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, task := range tasks {
		out = append(out, task.Title)
	}
	return out
}

// askAndWait pose une question depuis l'interface et rend le chemin de la
// conversation, une fois la réponse enregistrée.
func askAndWait(t *testing.T, s *Server, svc *assistant.Service, text string) string {
	t.Helper()
	rec := do(s, http.MethodPost, "/assistant", url.Values{"text": {text}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /assistant = %d", rec.Code)
	}
	svc.Wait()
	return rec.Header().Get("Location")
}

func setValidateMode(t *testing.T, s *Server) {
	t.Helper()
	if rec := do(s, http.MethodPost, "/assistant/settings", url.Values{"mode": {"validate"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("réglage = %d %s", rec.Code, rec.Body.String())
	}
}

func createTask(title string) func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
	return func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "En attente de ta validation."}, modelTool(ctx, req, "create_task", `{"title":"`+title+`"}`)
	}
}

func TestAssistantPage_ReglageAfficheEtEnregistre(t *testing.T) {
	s, _, _, _ := newValidationServer(t, nil)
	body := do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	for _, want := range []string{`action="/assistant/settings"`, `value="immediate" checked`, `value="validate"`, "tout de suite", "me les faire valider", "Préparer un brouillon de réponse", "jamais envoyé",
		// Archivage et « payé » attendent la validation (SEC-12).
		"archiver un email et le marquer payé attendent ta validation"} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
	setValidateMode(t, s)
	body = do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	if !strings.Contains(body, `value="validate" checked`) || strings.Contains(body, `value="immediate" checked`) {
		t.Error("le choix enregistré n'est pas coché")
	}
	if rec := do(s, http.MethodPost, "/assistant/settings", url.Values{"mode": {"autre"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("mode inventé = %d, veut 400", rec.Code)
	}

	// Sans changeset, la validation est indisponible.
	s.Assistant.Validation = false
	body = do(s, http.MethodGet, "/assistant/settings", nil).Body.String()
	if !strings.Contains(body, `value="validate" disabled`) || !strings.Contains(body, "indisponible") {
		t.Error("sans changeset, le choix validation doit être désactivé et expliqué")
	}
	if rec := do(s, http.MethodPost, "/assistant/settings", url.Values{"mode": {"validate"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("validation sans changeset = %d, veut 400", rec.Code)
	}
}

func TestAssistantConversation_ModificationsEnAttenteSousLaReponse(t *testing.T) {
	s, svc, _, base := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "prépare le paiement d'Acme")
	if titles := baseTaskTitles(t, base); len(titles) != 0 {
		t.Fatalf("base = %v, veut rien d'appliqué", titles)
	}
	ops := localPending(t, s)
	if len(ops) == 0 {
		t.Fatal("rien en attente")
	}
	body := do(s, http.MethodGet, path, nil).Body.String()
	for _, want := range []string{
		"en attente de ta validation",
		"Payer Acme",
		`action="` + path + `/changes/` + ops[0].ID + `/commit"`,
		`action="` + path + `/changes/` + ops[0].ID + `/discard"`,
		`action="` + path + `/changes/commit"`,
		"Valider tout",
		`href="/changes"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("conversation sans %q", want)
		}
	}
}

// Une réponse ancienne (sans identifiant) n'affiche aucun bloc.
func TestAssistantConversation_ReponseAncienneSansBloc(t *testing.T) {
	s, svc, _, _ := newValidationServer(t, nil)
	ctx := tenancy.WithScope(context.Background(), tenancy.LocalScope())
	c, err := svc.StartFor(ctx, tenancy.LocalScope(), "ancienne", "")
	if err != nil {
		t.Fatal(err)
	}
	store := svc.Store.For(tenancy.LocalScope())
	if err := store.Append(ctx, c.ID, assistant.Message{Role: assistant.RoleAssistant, Text: "Fait."}); err != nil {
		t.Fatal(err)
	}
	body := do(s, http.MethodGet, "/assistant/"+c.ID, nil).Body.String()
	if strings.Contains(body, "Valider tout") {
		t.Error("une réponse sans identifiant affiche un bloc de validation")
	}
}

func TestAssistantConversation_ValiderApplique(t *testing.T) {
	s, svc, _, base := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "q")
	ops := localPending(t, s)
	rec := do(s, http.MethodPost, path+"/changes/"+ops[len(ops)-1].ID+"/commit", url.Values{})
	if rec.Code != http.StatusOK {
		t.Fatalf("valider = %d", rec.Code)
	}
	if titles := baseTaskTitles(t, base); len(titles) != 1 || titles[0] != "Payer Acme" {
		t.Errorf("base = %v, veut la tâche validée", titles)
	}
	if strings.Contains(rec.Body.String(), "Valider tout") || len(localPending(t, s)) != 0 {
		t.Error("le bloc doit disparaître une fois tout validé")
	}
}

func TestAssistantConversation_ValiderToutLaReponse(t *testing.T) {
	n := 0
	s, svc, _, base := newValidationServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		n++
		if n == 1 {
			if err := modelTool(ctx, req, "create_task", `{"title":"Une"}`); err != nil {
				return assistant.Reply{}, err
			}
			return assistant.Reply{Text: "ok"}, modelTool(ctx, req, "create_task", `{"title":"Deux"}`)
		}
		return assistant.Reply{Text: "ok"}, modelTool(ctx, req, "create_task", `{"title":"Trois"}`)
	})
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "q1")
	id := strings.TrimPrefix(path, "/assistant/")
	if rec := do(s, http.MethodPost, path+"/messages", url.Values{"text": {"q2"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("seconde question = %d", rec.Code)
	}
	svc.Wait()
	conv, _, _ := svc.Get(tenancy.WithScope(context.Background(), tenancy.LocalScope()), id)
	first := conv.Messages[1].ReplyID
	if first == "" {
		t.Fatal("réponse sans identifiant")
	}
	rec := do(s, http.MethodPost, path+"/changes/commit", url.Values{"reply": {first}})
	if rec.Code != http.StatusOK {
		t.Fatalf("valider tout = %d", rec.Code)
	}
	titles := baseTaskTitles(t, base)
	if len(titles) != 2 || strings.Contains(strings.Join(titles, ","), "Trois") {
		t.Errorf("base = %v, veut Une et Deux seulement", titles)
	}
	if left := localPending(t, s); len(left) == 0 {
		t.Error("l'action de la seconde réponse doit rester en attente")
	}
}

func TestAssistantConversation_AnnulerRetire(t *testing.T) {
	s, svc, _, base := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "q")
	ops := localPending(t, s)
	rec := do(s, http.MethodPost, path+"/changes/"+ops[0].ID+"/discard", url.Values{})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != path {
		t.Fatalf("annuler = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if left := localPending(t, s); len(left) != 0 {
		t.Errorf("restent = %+v", left)
	}
	if titles := baseTaskTitles(t, base); len(titles) != 0 {
		t.Errorf("base = %v", titles)
	}
}

func TestAssistantConversation_ConflitAffiche(t *testing.T) {
	var taskID string
	s, svc, autre, base := newValidationServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		return assistant.Reply{Text: "ok"}, modelTool(ctx, req, "update_task", `{"id":"`+taskID+`","title":"Par l'assistant"}`)
	})
	ctx := context.Background()
	task, err := autre.NewTask(ctx, notes.TaskInput{Title: "Origine"})
	if err != nil {
		t.Fatal(err)
	}
	taskID = task.ID
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "renomme")
	if _, err := autre.SaveTask(ctx, task.ID, "Par l'autre", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	ops := localPending(t, s)
	rec := do(s, http.MethodPost, path+"/changes/"+ops[0].ID+"/commit", url.Values{})
	if rec.Code != http.StatusOK {
		t.Fatalf("valider = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "en base aujourd'hui :") || !strings.Contains(body, "conflict-inline") {
		t.Errorf("conflit non affiché : %s", body)
	}
	if got, _, _ := base.For(tenancy.LocalScope()).GetTask(ctx, task.ID); got.Title != "Par l'autre" {
		t.Errorf("base = %q : un conflit n'est jamais appliqué", got.Title)
	}
	if len(localPending(t, s)) == 0 {
		t.Error("l'opération en conflit doit rester en attente")
	}
}

func TestAssistantConversation_OperationEtrangere404(t *testing.T) {
	s, svc, _, _ := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	askAndWait(t, s, svc, "q")
	other := askAndWait(t, s, svc, "q2")
	ops := localPending(t, s)
	// L'opération de la première conversation, vue depuis la seconde.
	for _, p := range []string{other + "/changes/" + ops[0].ID + "/commit", other + "/changes/" + ops[0].ID + "/discard"} {
		if rec := do(s, http.MethodPost, p, url.Values{}); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, veut 404", p, rec.Code)
		}
	}
	for _, p := range []string{"/assistant/inconnue/changes/" + ops[0].ID + "/commit", "/assistant/inconnue/changes/" + ops[0].ID + "/discard", "/assistant/inconnue/changes/commit"} {
		if rec := do(s, http.MethodPost, p, url.Values{"reply": {"x"}}); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, veut 404", p, rec.Code)
		}
	}
	if len(localPending(t, s)) != len(ops) {
		t.Error("une requête refusée a touché aux opérations")
	}
}

func TestChanges_ActionAValiderMarqueeEtValidable(t *testing.T) {
	s, svc, _, base := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	path := askAndWait(t, s, svc, "q")
	ops := localPending(t, s)
	page := do(s, http.MethodGet, "/changes", nil).Body.String()
	for _, want := range []string{"🤖 à valider", `href="` + path + `"`, `action="/changes/` + ops[0].ID + `/commit"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page des changements sans %q", want)
		}
	}
	if rec := do(s, http.MethodPost, "/changes/"+ops[len(ops)-1].ID+"/commit", url.Values{}); rec.Code != http.StatusOK {
		t.Fatalf("valider = %d", rec.Code)
	}
	if titles := baseTaskTitles(t, base); len(titles) != 1 {
		t.Errorf("base = %v", titles)
	}
}

func TestChanges_DiscardCreationEmporteLaSuite(t *testing.T) {
	// L'assistant crée une tâche puis la coche : une modification qui suit
	// la création, sur la même entité.
	s, svc, _, _ := newValidationServer(t, func(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
		for _, tool := range req.Tools {
			if tool.Name != "create_task" {
				continue
			}
			out, err := tool.Call(ctx, json.RawMessage(`{"title":"Une"}`))
			if err != nil {
				return assistant.Reply{}, err
			}
			var res struct {
				Result struct {
					Task struct {
						ID string `json:"id"`
					} `json:"task"`
				} `json:"result"`
			}
			if err := json.Unmarshal([]byte(out), &res); err != nil {
				return assistant.Reply{}, err
			}
			return assistant.Reply{Text: "ok"}, modelTool(ctx, req, "complete_task", `{"id":"`+res.Result.Task.ID+`"}`)
		}
		return assistant.Reply{}, nil
	})
	setValidateMode(t, s)
	askAndWait(t, s, svc, "q")
	ops := localPending(t, s)
	if len(ops) < 2 {
		t.Fatalf("en attente = %+v, veut la création et sa suite", ops)
	}
	if rec := do(s, http.MethodPost, "/changes/"+ops[0].ID+"/discard", url.Values{}); rec.Code != http.StatusSeeOther {
		t.Fatalf("abandon = %d", rec.Code)
	}
	if left := localPending(t, s); len(left) != 0 {
		t.Errorf("restent = %+v : abandonner une création emporte sa suite", left)
	}
}

func TestSidebar_ActionsAValiderComptéesAPart(t *testing.T) {
	s, svc, _, _ := newValidationServer(t, createTask("Payer Acme"))
	setValidateMode(t, s)
	askAndWait(t, s, svc, "q")
	side := do(s, http.MethodGet, "/sidebar", nil).Body.String()
	if !strings.Contains(side, "1 action de l&#39;assistant à valider") || strings.Contains(side, "à trancher") {
		t.Errorf("barre latérale : %s", side)
	}
}
