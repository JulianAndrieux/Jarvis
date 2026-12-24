package dbsync

import (
	"bytes"
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// testStateStoreContract : ce que tout StateStore doit garantir (fake et Mongo).
func testStateStoreContract(t *testing.T, s StateStore) {
	ctx := context.Background()
	got, err := s.Load(ctx)
	if err != nil || got != nil {
		t.Fatalf("Load vide = %v, %v ; want nil, nil", got, err)
	}
	token, _ := bson.Marshal(bson.D{{Key: "_data", Value: "8263A1"}})
	at := time.Date(2026, 12, 21, 22, 0, 0, 0, time.UTC)
	want := State{ResumeToken: token, SeededAt: at, LastAppliedAt: at.Add(time.Minute), Applied: 42}
	if err := s.Save(ctx, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err = s.Load(ctx)
	if err != nil || got == nil {
		t.Fatalf("Load = %v, %v", got, err)
	}
	if !bytes.Equal(got.ResumeToken, want.ResumeToken) {
		t.Errorf("jeton = %v, want %v", got.ResumeToken, want.ResumeToken)
	}
	if !got.SeededAt.Equal(want.SeededAt) || !got.LastAppliedAt.Equal(want.LastAppliedAt) || got.Applied != 42 {
		t.Errorf("état = %+v, want %+v", got, want)
	}
	// Écrasé, pas ajouté.
	want.Applied = 43
	if err := s.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(ctx); got.Applied != 43 {
		t.Errorf("Applied = %d, want 43", got.Applied)
	}
}

func TestFakeStateStore_Contract(t *testing.T) {
	testStateStoreContract(t, &FakeStateStore{})
}

// Un état enregistré n'est pas partagé avec l'appelant : le modifier après
// coup ne change pas ce qui est stocké.
func TestFakeStateStore_Copies(t *testing.T) {
	s := &FakeStateStore{}
	tok := bson.Raw{1, 2, 3}
	s.Save(context.Background(), State{ResumeToken: tok})
	tok[0] = 9
	got, _ := s.Load(context.Background())
	if got.ResumeToken[0] != 1 {
		t.Error("le jeton stocké a changé avec celui de l'appelant")
	}
}
