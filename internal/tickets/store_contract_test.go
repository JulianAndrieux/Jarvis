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

func TestFakeStore_DeployStartedContract(t *testing.T) {
	testStoreDeployStarted(t, NewFakeStore(), "t-deploy")
}
