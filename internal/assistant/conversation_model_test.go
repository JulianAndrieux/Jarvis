package assistant

import (
	"context"
	"errors"
	"testing"
)

// Une discussion ouverte avec un modèle le garde, même si le réglage du
// user change ensuite.
func TestStartQuestion_ModelPinsConversation(t *testing.T) {
	svc, claude, local := modelFixture(ModelClaude)
	ctx := context.Background()
	conv, err := svc.StartQuestion(ctx, Question{Text: "bonjour", Model: ModelLocalDocuments})
	if err != nil {
		t.Fatal(err)
	}
	if conv.Model != ModelLocalDocuments {
		t.Errorf("conv.Model = %q", conv.Model)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 1 {
		t.Fatalf("appels : claude %d, local %d", claude.count(), local.count())
	}
	if m := lastReply(t, svc, ctx, conv.ID); m.Model != "Qwen3-8B · local" {
		t.Errorf("modèle de la réponse = %q", m.Model)
	}
	if err := svc.SetModel(ctx, ModelClaude); err != nil {
		t.Fatal(err)
	}
	if err := svc.AskQuestion(ctx, conv.ID, Question{Text: "encore"}); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 2 {
		t.Errorf("suite : claude %d, local %d", claude.count(), local.count())
	}
}

func TestStartQuestion_UnknownModel(t *testing.T) {
	svc, _, _ := modelFixture(ModelClaude)
	ctx := context.Background()
	if _, err := svc.StartQuestion(ctx, Question{Text: "x", Model: "gpt"}); !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("err = %v, veut ErrUnknownModel", err)
	}
	if l, _ := svc.List(ctx); len(l) != 0 {
		t.Errorf("conversation créée : %+v", l)
	}
}

func webFixture() (*Service, *fakeRunner, *fakeRunner) {
	svc, claude, local := modelFixture(ModelClaude)
	svc.Models[0].Web = true
	return svc, claude, local
}

func TestStartQuestion_WebRefusedForLocalModel(t *testing.T) {
	svc, _, _ := webFixture()
	ctx := context.Background()
	if _, err := svc.StartQuestion(ctx, Question{Text: "x", Web: true, Model: ModelLocalDocuments}); !errors.Is(err, ErrWebUnavailable) {
		t.Fatalf("err = %v, veut ErrWebUnavailable", err)
	}
	if l, _ := svc.List(ctx); len(l) != 0 {
		t.Errorf("conversation créée : %+v", l)
	}
	// Le même avec Claude choisi explicitement : accepté.
	if _, err := svc.StartQuestion(ctx, Question{Text: "x", Web: true, Model: ModelClaude}); err != nil {
		t.Errorf("Claude avec le web : %v", err)
	}
	svc.Wait()
}

func TestAskQuestion_WebFollowsConversationModel(t *testing.T) {
	svc, _, _ := webFixture()
	ctx := context.Background()
	conv, err := svc.StartQuestion(ctx, Question{Text: "x", Model: ModelLocalDocuments})
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if !svc.WebAvailable(ctx) {
		t.Fatal("le défaut (Claude) devrait lire le web")
	}
	if err := svc.AskQuestion(ctx, conv.ID, Question{Text: "y", Web: true}); !errors.Is(err, ErrWebUnavailable) {
		t.Errorf("err = %v, veut ErrWebUnavailable", err)
	}
	if err := svc.AskQuestion(ctx, "absent", Question{Text: "y", Web: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("conversation absente : %v, veut ErrNotFound", err)
	}
}

func TestConversationWithoutModel_FollowsSetting(t *testing.T) {
	svc, claude, local := modelFixture(ModelClaude)
	ctx := context.Background()
	conv, err := svc.StartQuestion(ctx, Question{Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if conv.Model != "" {
		t.Errorf("conv.Model = %q, veut vide", conv.Model)
	}
	svc.Wait()
	if err := svc.SetModel(ctx, ModelLocalDocuments); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ask(ctx, conv.ID, "y"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 1 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}
	opt, err := svc.ConversationModel(ctx, conv)
	if err != nil || opt.ID != ModelLocalDocuments {
		t.Errorf("ConversationModel = %+v, %v", opt, err)
	}
}

func TestPinnedModelNoLongerProposed_FallsBack(t *testing.T) {
	ctx := context.Background()

	// Un modèle non local fixé qui n'est plus proposé : le défaut.
	svc, _, _ := modelFixture(ModelLocalDocuments)
	svc.Models = svc.Models[1:]
	opt, err := svc.ConversationModel(ctx, Conversation{Model: ModelClaude})
	if err != nil || opt.ID != ModelLocalDocuments {
		t.Errorf("repli = %+v, %v", opt, err)
	}

	// Un modèle local fixé qui a disparu : un autre modèle local, jamais
	// Claude.
	svc, claude, local := modelFixture(ModelClaude)
	opt, err = svc.ConversationModel(ctx, Conversation{Model: ModelLocalCode})
	if err != nil || opt.ID != ModelLocalDocuments {
		t.Errorf("repli local = %+v, %v", opt, err)
	}
	if err := svc.Store.For(svc.scope(ctx)).Create(ctx, Conversation{ID: "c1", Model: ModelLocalCode}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ask(ctx, "c1", "x"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 0 || local.count() != 1 {
		t.Errorf("appels : claude %d, local %d", claude.count(), local.count())
	}

	// Aucun modèle local : erreur plutôt qu'un envoi chez Anthropic.
	svc, claude, _ = modelFixture(ModelClaude)
	svc.Models = svc.Models[:1]
	if _, err := svc.ConversationModel(ctx, Conversation{Model: ModelLocalCode}); err == nil {
		t.Error("aucun modèle local : pas d'erreur")
	}
	if err := svc.Store.For(svc.scope(ctx)).Create(ctx, Conversation{ID: "c2", Model: ModelLocalCode}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ask(ctx, "c2", "x"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if claude.count() != 0 {
		t.Errorf("Claude appelé %d fois pour une discussion locale", claude.count())
	}
	if m := lastReply(t, svc, ctx, "c2"); m.Error == "" {
		t.Errorf("réponse sans erreur : %+v", m)
	}
}

func TestWebAvailableFor(t *testing.T) {
	svc, _, _ := webFixture()
	ctx := context.Background()
	if !svc.WebAvailableFor(ctx, Conversation{Model: ModelClaude}) {
		t.Error("Claude : web indisponible")
	}
	if svc.WebAvailableFor(ctx, Conversation{Model: ModelLocalDocuments}) {
		t.Error("local : web disponible")
	}
	if !svc.WebAvailableFor(ctx, Conversation{}) {
		t.Error("sans modèle (défaut Claude) : web indisponible")
	}
}
