//go:build integration

package sysmon

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Contre une vraie base (MONGO_URI) : une base jetable, deux collections.
func TestMongoSizer_RealServer(t *testing.T) {
	uri := os.Getenv("MONGO_URI")
	if uri == "" {
		t.Skip("MONGO_URI absent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	name := fmt.Sprintf("jarvis_sysmon_test_%d", time.Now().UnixNano())
	db := client.Database(name)
	defer db.Drop(context.Background())
	for _, c := range []string{"a", "b"} {
		if _, err := db.Collection(c).InsertOne(ctx, bson.D{{Key: "x", Value: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	got := MongoSizer{Server: DBServer{Name: "test"}, Client: client, DB: name}.Sizes(ctx)
	if got.Err != "" {
		t.Fatalf("erreur : %s", got.Err)
	}
	found := false
	for _, d := range got.Databases {
		found = found || d.Name == name
	}
	if !found {
		t.Errorf("base %s absente de la liste : %+v", name, got.Databases)
	}
	if got.Jarvis == nil || got.Jarvis.Collections != 2 {
		t.Errorf("dbStats = %+v", got.Jarvis)
	}
	if len(got.Collections) == 0 && got.Note == "" {
		t.Error("ni collections ni note")
	}
}
