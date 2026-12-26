package assistant

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func TestPickModel(t *testing.T) {
	opts := []ModelOption{
		{ID: ModelClaude, Label: "Claude"},
		{ID: ModelLocalDocuments, Label: "Qwen3-8B · local", Local: true},
	}
	cases := []struct {
		name, wanted, fallback, want string
		ok                           bool
	}{
		{"demandé et disponible", ModelLocalDocuments, ModelClaude, ModelLocalDocuments, true},
		{"demandé inconnu : repli", "autre", ModelLocalDocuments, ModelLocalDocuments, true},
		{"rien demandé : repli", "", ModelClaude, ModelClaude, true},
		{"repli inconnu : première option", "autre", "inconnu", ModelClaude, true},
	}
	for _, c := range cases {
		got, ok := PickModel(opts, c.wanted, c.fallback)
		if ok != c.ok || got.ID != c.want {
			t.Errorf("%s : PickModel = %+v, %v ; veut %s", c.name, got, ok, c.want)
		}
	}
	if _, ok := PickModel(nil, ModelClaude, ModelClaude); ok {
		t.Error("liste vide : ok = true")
	}
}

// modelFixture : un service avec deux modèles, chacun un runner qui garde
// ses appels.
func modelFixture(def string) (*Service, *fakeRunner, *fakeRunner) {
	claude := &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "par Claude"}, nil }}
	local := &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "en local"}, nil }}
	svc, _ := newService(nil)
	svc.Settings = NewFakeSettingsStore()
	svc.Models = []ModelOption{
		{ID: ModelClaude, Label: "Claude", Runner: claude},
		{ID: ModelLocalDocuments, Label: "Qwen3-8B · local", Local: true, Runner: local},
	}
	svc.DefaultModel = def
	return svc, claude, local
}

func (f *fakeRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func lastReply(t *testing.T, svc *Service, ctx context.Context, id string) Message {
	t.Helper()
	c, ok, err := svc.Get(ctx, id)
	if err != nil || !ok || len(c.Messages) == 0 {
		t.Fatalf("conversation = %+v, %v, %v", c, ok, err)
	}
	return c.Messages[len(c.Messages)-1]
}

func TestService_UsesDefaultModelWhenNothingSet(t *testing.T) {
	svc, claude, local := modelFixture(ModelLocalDocuments)
	ctx := context.Background()
	conv, err := svc.Start(ctx, "bonjour")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
	if m := lastReply(t, svc, ctx, conv.ID); m.Text != "en local" || m.Model != "Qwen3-8B · local" {
		t.Errorf("réponse = %+v", m)
	}
	if got, err := svc.ModelChoice(ctx); err != nil || got.ID != ModelLocalDocuments {
		t.Errorf("ModelChoice = %+v, %v", got, err)
	}
}

// Vie privée : l'utilisateur qui choisit le local n'envoie rien à Claude,
// et inversement.
func TestService_UsesUserModel(t *testing.T) {
	svc, claude, local := modelFixture(ModelLocalDocuments)
	ctx := context.Background()
	if err := svc.SetModel(ctx, ModelClaude); err != nil {
		t.Fatal(err)
	}
	conv, err := svc.Start(ctx, "bonjour")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 1 || local.count() != 0 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
	if m := lastReply(t, svc, ctx, conv.ID); m.Model != "Claude" {
		t.Errorf("modèle de la réponse = %q", m.Model)
	}
	if err := svc.SetModel(ctx, ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ask(ctx, conv.ID, "encore"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 1 || local.count() != 1 {
		t.Errorf("après le choix du local : claude %d, local %d", claude.count(), local.count())
	}
}

func TestService_ModelIsPerUserAndPerEnv(t *testing.T) {
	svc, claude, local := modelFixture(ModelClaude)
	alice := tenancy.WithScope(context.Background(), userScope("envA", "alice"))
	aliceB := tenancy.WithScope(context.Background(), userScope("envB", "alice"))
	bob := tenancy.WithScope(context.Background(), userScope("envA", "bob"))
	if err := svc.SetModel(alice, ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		ctx  context.Context
		want string
	}{{alice, ModelLocalDocuments}, {aliceB, ModelClaude}, {bob, ModelClaude}} {
		if got, _ := svc.ModelChoice(c.ctx); got.ID != c.want {
			t.Errorf("ModelChoice = %s, veut %s", got.ID, c.want)
		}
	}
	if _, err := svc.Start(alice, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Start(bob, "b"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 1 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
}

func TestService_SetModelRejectsUnknown(t *testing.T) {
	svc, _, _ := modelFixture(ModelClaude)
	ctx := context.Background()
	if err := svc.SetModel(ctx, "gpt"); !errors.Is(err, ErrUnknownModel) {
		t.Errorf("SetModel(inconnu) = %v", err)
	}
	if _, ok, _ := svc.Settings.For(tenancy.LocalScope()).Get(ctx); ok {
		t.Error("un modèle inconnu a été enregistré")
	}
	// Sans réglages : erreur explicite.
	svc.Settings = nil
	if err := svc.SetModel(ctx, ModelClaude); err == nil {
		t.Error("SetModel sans réglages : pas d'erreur")
	}
}

func TestService_SetModelKeepsModeAndSetModeKeepsModel(t *testing.T) {
	svc, _, _ := modelFixture(ModelClaude)
	svc.Validation = true
	ctx := context.Background()
	if err := svc.SetMode(ctx, ModeValidate); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetModel(ctx, ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	if m, _ := svc.Mode(ctx); m != ModeValidate {
		t.Errorf("SetModel a effacé le mode : %s", m)
	}
	if err := svc.SetMode(ctx, ModeImmediate); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.ModelChoice(ctx); got.ID != ModelLocalDocuments {
		t.Errorf("SetMode a effacé le modèle : %s", got.ID)
	}
}

func TestService_UnavailableSavedModelFallsBack(t *testing.T) {
	svc, claude, local := modelFixture(ModelLocalDocuments)
	ctx := context.Background()
	if err := svc.Settings.For(tenancy.LocalScope()).Set(ctx, Settings{Model: ModelLocalCode, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.ModelChoice(ctx); err != nil || got.ID != ModelLocalDocuments {
		t.Errorf("ModelChoice = %+v, %v", got, err)
	}
	if _, err := svc.Start(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
}

func TestService_LegacyRunnerWithoutModels(t *testing.T) {
	runner := &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, _ := newService(runner)
	ctx := context.Background()
	conv, err := svc.Start(ctx, "x")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if m := lastReply(t, svc, ctx, conv.ID); m.Text != "ok" || m.Model != "" {
		t.Errorf("réponse = %+v", m)
	}
	if opts := svc.ModelOptions(); len(opts) != 0 {
		t.Errorf("options = %+v", opts)
	}
	// Sans aucun modèle : refus explicite.
	svc.Runner = nil
	if err := svc.Ask(ctx, conv.ID, "y"); err == nil {
		t.Error("Ask sans modèle : pas d'erreur")
	}
}

// AskAndWait (les consignes planifiées) suit le modèle du propriétaire.
func TestAskAndWait_UsesOwnersModel(t *testing.T) {
	svc, claude, local := modelFixture(ModelClaude)
	owner := tenancy.Scope{Env: "envA", User: "alice", Session: "schedule:x", Role: tenancy.RoleMember}
	if err := svc.SetModel(tenancy.WithScope(context.Background(), owner), ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	conv, err := svc.StartFor(context.Background(), owner, "Résumé", "x")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := svc.AskAndWait(context.Background(), owner, conv.ID, "Résume")
	if err != nil || msg.Model != "Qwen3-8B · local" {
		t.Fatalf("AskAndWait = %+v, %v", msg, err)
	}
	if claude.count() != 0 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
}
