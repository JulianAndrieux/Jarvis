//go:build integration

package agents

import (
	"context"
	"os"
	"regexp"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func newTestMongoStore(t *testing.T) *MongoStore {
	t.Helper()
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI non défini, test ignoré")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := NewMongoStore(ctx, uri, "jarvis", "agents_test")
	if err != nil {
		t.Fatalf("NewMongoStore() error = %v", err)
	}
	return s
}

// MongoStore passe le même contrat que FakeStore (audit QUA-10).
func TestMongoStore_Contract(t *testing.T) {
	s := newTestMongoStore(t)
	stamp := time.Now().Format("150405.000000")
	t.Cleanup(func() {
		_, _ = s.Collection.DeleteMany(context.Background(), bson.M{"_id": bson.M{"$regex": "^contract-" + regexp.QuoteMeta(stamp)}})
	})
	storeContract(t, s, stamp)
}
