//go:build integration

package backup

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Vrai mongodump puis mongorestore sur une base jetable de MONGO_LOCAL_URI.
func TestBackup_RestoreRoundTrip(t *testing.T) {
	uri := os.Getenv("MONGO_LOCAL_URI")
	if uri == "" {
		t.Skip("MONGO_LOCAL_URI absent")
	}
	dump, err1 := exec.LookPath("mongodump")
	restore, err2 := exec.LookPath("mongorestore")
	if err1 != nil || err2 != nil {
		t.Skip("mongodump/mongorestore introuvables")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Disconnect(ctx)
	src, dst := c.Database("jarvis_backup_test"), c.Database("jarvis_restore_test")
	src.Drop(ctx)
	dst.Drop(ctx)
	defer src.Drop(ctx)
	defer dst.Drop(ctx)
	src.Collection("jobs").InsertOne(ctx, bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 1}})
	src.Collection("jobs_deploycheck").InsertOne(ctx, bson.D{{Key: "_id", Value: "x"}})

	path := filepath.Join(t.TempDir(), "jarvis.archive.gz")
	d := MongodumpDumper{Bin: dump, URI: uri, Database: "jarvis_backup_test",
		Exclude: func(context.Context) ([]string, error) { return []string{"jobs_deploycheck"}, nil }}
	if err := d.Dump(ctx, path); err != nil {
		t.Fatalf("Dump: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) < 2 || !bytes.Equal(b[:2], []byte{0x1f, 0x8b}) {
		t.Fatalf("archive : %d octets, %v", len(b), err)
	}
	cfg := filepath.Join(t.TempDir(), "cfg.yaml")
	os.WriteFile(cfg, []byte("uri: \""+uri+"\"\n"), 0o600)
	out, err := exec.CommandContext(ctx, restore, "--config="+cfg, "--archive="+path, "--gzip",
		"--nsFrom=jarvis_backup_test.*", "--nsTo=jarvis_restore_test.*").CombinedOutput()
	if err != nil {
		t.Fatalf("mongorestore : %v\n%s", err, out)
	}
	if n, _ := dst.Collection("jobs").CountDocuments(ctx, bson.D{}); n != 1 {
		t.Errorf("jobs restaurés = %d", n)
	}
	if n, _ := dst.Collection("jobs_deploycheck").CountDocuments(ctx, bson.D{}); n != 0 {
		t.Errorf("collection de contrôle sauvegardée : %d", n)
	}
}
