package tickets

import (
	"context"
	"testing"
	"time"
)

// testStoreDeployStarted : contrat commun Fake/Mongo de la marque « Deploy a
// commencé » — écriture ciblée, jamais touchée par Update, effaçable.
func testStoreDeployStarted(t *testing.T, s Store, id string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	tk := Ticket{ID: id, Title: "Déploiement", Status: Deploying, CreatedAt: now, UpdatedAt: now}
	if err := s.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); !got.DeployStartedAt.IsZero() {
		t.Fatalf("new ticket: DeployStartedAt = %v, want zero", got.DeployStartedAt)
	}

	at := time.Now().Truncate(time.Millisecond)
	if err := s.SetDeployStarted(ctx, id, at); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); !got.DeployStartedAt.Equal(at) {
		t.Fatalf("after SetDeployStarted: %v, want %v", got.DeployStartedAt, at)
	}

	// Une copie ancienne passée à Update n'efface pas la marque.
	old := tk
	old.Status = Review
	if err := s.Update(ctx, old); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, id)
	if !got.DeployStartedAt.Equal(at) || got.Status != Review {
		t.Fatalf("after Update: started %v status %s", got.DeployStartedAt, got.Status)
	}

	if err := s.SetDeployStarted(ctx, id, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); !got.DeployStartedAt.IsZero() {
		t.Fatalf("after clear: %v, want zero", got.DeployStartedAt)
	}

	if err := s.SetDeployStarted(ctx, id, at); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(ctx, Review)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range list {
		if l.ID == id {
			found = true
			if !l.DeployStartedAt.Equal(at) {
				t.Errorf("List: DeployStartedAt = %v, want %v", l.DeployStartedAt, at)
			}
		}
	}
	if !found {
		t.Error("List: ticket absent")
	}

	if err := s.SetDeployStarted(ctx, id+"-inconnu", at); err == nil {
		t.Error("SetDeployStarted on unknown id: error = nil")
	}
}

// testStorePause : contrat commun Fake/Mongo des champs de pause (limite
// d'usage de Claude) — écrits par Update, relus (Get et List), effaçables.
func testStorePause(t *testing.T, s Store, id string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	tk := Ticket{ID: id, Title: "Pause", Status: Analyzing, Agent: AgentClaude, CreatedAt: now, UpdatedAt: now}
	if err := s.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	at := now.Add(2 * time.Hour)
	tk.Status, tk.PausedStage, tk.ResumeAt, tk.PausedFeedback = Paused, Developing, at, "reprends"
	if err := s.Update(ctx, tk); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, id)
	if got.Status != Paused || got.PausedStage != Developing || !got.ResumeAt.Equal(at) || got.PausedFeedback != "reprends" {
		t.Fatalf("after Update: %s %s %v %q", got.Status, got.PausedStage, got.ResumeAt, got.PausedFeedback)
	}
	list, err := s.List(ctx, Paused)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range list {
		if l.ID == id {
			found = l.ResumeAt.Equal(at) && l.PausedStage == Developing
		}
	}
	if !found {
		t.Error("List(Paused): ticket absent or without its resume time")
	}
	tk.Status, tk.PausedStage, tk.ResumeAt, tk.PausedFeedback = Developing, "", time.Time{}, ""
	if err := s.Update(ctx, tk); err != nil {
		t.Fatal(err)
	}
	got, _, _ = s.Get(ctx, id)
	if got.PausedStage != "" || !got.ResumeAt.IsZero() || got.PausedFeedback != "" {
		t.Fatalf("after clear: %s %v %q", got.PausedStage, got.ResumeAt, got.PausedFeedback)
	}
}

func TestFakeStore_PauseContract(t *testing.T) {
	testStorePause(t, NewFakeStore(), "t-pause")
}

func TestFakeStore_DeployStartedContract(t *testing.T) {
	testStoreDeployStarted(t, NewFakeStore(), "t-deploy")
}

// testStoreHasTitlePrefix : contrat commun Fake/Mongo de la recherche par
// début de titre (création idempotente des tickets d'audit) — sans borne,
// tous statuts confondus, préfixe pris littéralement.
func testStoreHasTitlePrefix(t *testing.T, s Store, prefix string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	id := "prefix-" + now.Format("150405.000000")
	if err := s.Create(ctx, Ticket{ID: id, Title: prefix + " 10 — dix (a.b)", Status: Cancelled, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	defer s.Delete(ctx, id)
	for p, want := range map[string]bool{
		prefix + " 10 —":           true,
		prefix + " 10 — d":         true,
		prefix + " 1 —":            false,
		prefix + " 1":              true,
		prefix + " 10 — dix (a.b)": true,
		prefix + " 10 — dix (a.c)": false,
		prefix + " 10 — dix (a?b)": false,
		"dix":                      false,
	} {
		got, err := s.HasTitlePrefix(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("HasTitlePrefix(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestFakeStore_HasTitlePrefixContract(t *testing.T) {
	testStoreHasTitlePrefix(t, NewFakeStore(), "Contrat")
}

// testStoreKind : contrat commun Fake/Mongo du type de ticket — écrit à la
// création et par SetKind, jamais par Update (une copie ancienne ne
// l'écrase pas), effaçable.
func testStoreKind(t *testing.T, s Store, id string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	tk := Ticket{ID: id, Title: "Type", Status: Draft, Kind: KindBug, CreatedAt: now, UpdatedAt: now}
	if err := s.Create(ctx, tk); err != nil {
		t.Fatal(err)
	}
	old, _, _ := s.Get(ctx, id)
	if old.Kind != KindBug {
		t.Fatalf("after Create: Kind = %q, want %q", old.Kind, KindBug)
	}
	if err := s.SetKind(ctx, id, KindErgonomics); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); got.Kind != KindErgonomics {
		t.Fatalf("after SetKind: Kind = %q, want %q", got.Kind, KindErgonomics)
	}
	old.Title = "Type modifié"
	if err := s.Update(ctx, old); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Get(ctx, id)
	if got.Title != "Type modifié" || got.Kind != KindErgonomics {
		t.Fatalf("after Update of an old copy: title %q kind %q, want the kind kept", got.Title, got.Kind)
	}
	if err := s.SetKind(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.Get(ctx, id); got.Kind != "" {
		t.Fatalf("after clear: Kind = %q, want empty", got.Kind)
	}
	if err := s.SetKind(ctx, id+"-inconnu", KindBug); err == nil {
		t.Error("SetKind on unknown id: error = nil")
	}
}

func TestFakeStore_KindContract(t *testing.T) {
	testStoreKind(t, NewFakeStore(), "t-kind")
}
