//go:build integration

package changes

import (
	"context"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func mongoURI(t *testing.T) string {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	return uri
}

// cleanupEnvs retire, en fin de test, tout ce que le contrat a écrit.
func cleanupEnvs(t *testing.T, c *mongo.Collection, stamp string) {
	envA, envB := contractEnvs(stamp)
	t.Cleanup(func() {
		_, _ = c.DeleteMany(context.Background(), bson.M{"env_id": bson.M{"$in": []string{string(envA), string(envB)}}})
	})
}

// MongoJournal passe le même contrat que FakeJournal (audit QUA-10).
func TestMongoJournal_Contract(t *testing.T) {
	uri := mongoURI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	j, err := NewMongoJournal(ctx, uri, "jarvis", "changes_test")
	if err != nil {
		t.Fatalf("NewMongoJournal : %v", err)
	}
	stamp := "j" + time.Now().Format("150405.000000")
	cleanupEnvs(t, j.Ops, stamp)
	journalContract(t, j, stamp)
}

// MongoChangesetStore passe le même contrat que FakeChangesetStore.
func TestMongoChangesetStore_Contract(t *testing.T) {
	uri := mongoURI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := NewMongoChangesetStore(ctx, uri, "jarvis", "changeset_test")
	if err != nil {
		t.Fatalf("NewMongoChangesetStore : %v", err)
	}
	stamp := "o" + time.Now().Format("150405.000000")
	cleanupEnvs(t, s.Ops, stamp)
	changesetContract(t, s, stamp)
}
