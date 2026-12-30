//go:build integration

package dbsync

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Tests contre de vraies bases : MONGO_LOCAL_URI (la base locale, en replica
// set pour le réplicateur) et MONGO_URI (Atlas). Jamais la base jarvis
// réelle : des bases jetables, supprimées à la fin.

func connect(t *testing.T, env string) *mongo.Client {
	t.Helper()
	uri := os.Getenv(env)
	if uri == "" {
		t.Skipf("%s absent", env)
	}
	c, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Ping(ctx, nil); err != nil {
		t.Skipf("%s injoignable : %v", env, err)
	}
	t.Cleanup(func() { c.Disconnect(context.Background()) })
	return c
}

func freshDB(t *testing.T, c *mongo.Client, name string) *mongo.Database {
	t.Helper()
	db := c.Database(name)
	// Atlas refuse parfois de supprimer une base (droits, suppression
	// précédente en cours) : les collections, une à une, sinon les restes d'un
	// passage faussent le suivant.
	empty := func() {
		ctx := context.Background()
		if err := db.Drop(ctx); err != nil {
			t.Logf("suppression de %s : %v", name, err)
		}
		names, err := db.ListCollectionNames(ctx, bson.D{})
		if err != nil {
			t.Errorf("collections de %s : %v", name, err)
		}
		for _, n := range names {
			t.Logf("%s.%s restait après la suppression", name, n)
			if err := db.Collection(n).Drop(ctx); err != nil {
				t.Errorf("suppression de %s.%s : %v", name, n, err)
			}
		}
	}
	empty()
	t.Cleanup(empty)
	return db
}

func TestMongoStateStore_Contract(t *testing.T) {
	c := connect(t, "MONGO_LOCAL_URI")
	db := freshDB(t, c, "jarvis_syncstate_test")
	testStateStoreContract(t, MongoStateStore{Coll: db.Collection("_jarvis_sync_test")})
}

func insert(t *testing.T, db *mongo.Database, coll string, docs ...bson.D) {
	t.Helper()
	for _, d := range docs {
		if _, err := db.Collection(coll).InsertOne(context.Background(), d); err != nil {
			t.Fatal(err)
		}
	}
}

func count(t *testing.T, db *mongo.Database, coll string) int64 {
	t.Helper()
	n, err := db.Collection(coll).CountDocuments(context.Background(), bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMirror_ConvergesDestination(t *testing.T) {
	c := connect(t, "MONGO_LOCAL_URI")
	src := freshDB(t, c, "jarvis_mirror_test_src")
	dst := freshDB(t, c, "jarvis_mirror_test_dst")
	ctx := context.Background()
	oid := bson.NewObjectID()
	insert(t, src, "jobs", bson.D{{Key: "_id", Value: "A"}, {Key: "v", Value: 1}}, bson.D{{Key: "_id", Value: "B"}, {Key: "v", Value: 2}}, bson.D{{Key: "_id", Value: "C"}, {Key: "v", Value: 3}})
	insert(t, src, "jobs_files.chunks", bson.D{{Key: "_id", Value: oid}, {Key: "data", Value: bson.Binary{Data: []byte("%PDF-1.4")}}})
	insert(t, src, "jobs_deploycheck", bson.D{{Key: "_id", Value: "X"}})
	insert(t, dst, "jobs", bson.D{{Key: "_id", Value: "B"}, {Key: "v", Value: 99}}, bson.D{{Key: "_id", Value: "D"}})
	if _, err := src.Collection("jobs").Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "v", Value: 1}}, Options: options.Index().SetUnique(true).SetName("env_name")}); err != nil {
		t.Fatal(err)
	}

	rep, err := Mirror(ctx, src, dst, nil, 2, nil)
	if err != nil {
		t.Fatalf("Mirror: %v", err)
	}
	if rep.Upserted < 4 || rep.Deleted != 1 || rep.Indexes != 1 {
		t.Errorf("rapport = %+v", rep)
	}
	var b bson.M
	if err := dst.Collection("jobs").FindOne(ctx, bson.D{{Key: "_id", Value: "B"}}).Decode(&b); err != nil || b["v"] != int32(2) {
		t.Errorf("B = %v, %v", b, err)
	}
	if count(t, dst, "jobs") != 3 {
		t.Errorf("jobs = %d, want 3 (D supprimé)", count(t, dst, "jobs"))
	}
	var chunk bson.M
	if err := dst.Collection("jobs_files.chunks").FindOne(ctx, bson.D{{Key: "_id", Value: oid}}).Decode(&chunk); err != nil {
		t.Errorf("chunk GridFS : %v", err)
	} else if bin, ok := chunk["data"].(bson.Binary); !ok || !bytes.Equal(bin.Data, []byte("%PDF-1.4")) {
		t.Errorf("chunk = %v", chunk)
	}
	if count(t, dst, "jobs_deploycheck") != 0 {
		t.Error("collection de contrôle copiée")
	}
	specs, _ := dst.Collection("jobs").Indexes().ListSpecifications(ctx)
	found := false
	for _, s := range specs {
		if s.Name == "env_name" && s.Unique != nil && *s.Unique {
			found = true
		}
	}
	if !found {
		t.Errorf("index unique absent de la destination : %+v", specs)
	}

	// Seconde passe : rien à supprimer, pas d'erreur sur les index présents.
	rep, err = Mirror(ctx, src, dst, nil, 0, nil)
	if err != nil || rep.Deleted != 0 {
		t.Errorf("seconde passe : %+v, %v", rep, err)
	}
}

// Bout en bout : écritures dans la base locale (replica set) visibles sur
// Atlas ; arrêt, écriture, redémarrage : rattrapée grâce au jeton.
func TestReplicator_LocalToAtlas_EndToEnd(t *testing.T) {
	local := connect(t, "MONGO_LOCAL_URI")
	atlas := connect(t, "MONGO_URI")
	src := freshDB(t, local, "jarvis_sync_test")
	dst := freshDB(t, atlas, "jarvis_sync_test")
	ctx := context.Background()
	opener := MongoOpener{DB: src}
	if _, err := CurrentToken(ctx, opener); err != nil {
		t.Skipf("change streams indisponibles (replica set ?) : %v", err)
	}
	state := MongoStateStore{Coll: src.Collection(StateCollection)}
	token, _ := CurrentToken(ctx, opener)
	state.Save(ctx, State{ResumeToken: token})

	start := func() (context.CancelFunc, chan struct{}) {
		r := &Replicator{Opener: opener, Target: MongoTarget{DB: dst}, State: state, Logf: t.Logf}
		rctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { r.Run(rctx); close(done) }()
		return cancel, done
	}
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("%s : jamais vu sur Atlas", what)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	cancel, done := start()
	insert(t, src, "jobs", bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 1}})
	src.Collection("jobs").UpdateOne(ctx, bson.D{{Key: "_id", Value: "j1"}}, bson.D{{Key: "$set", Value: bson.D{{Key: "v", Value: 2}}}})
	insert(t, src, "jobs_files.files", bson.D{{Key: "_id", Value: bson.NewObjectID()}, {Key: "length", Value: 8}})
	insert(t, src, "jobs_deploycheck", bson.D{{Key: "_id", Value: "x"}})
	waitFor("update", func() bool {
		var d bson.M
		return dst.Collection("jobs").FindOne(ctx, bson.D{{Key: "_id", Value: "j1"}}).Decode(&d) == nil && d["v"] == int32(2)
	})
	waitFor("GridFS", func() bool { return count(t, dst, "jobs_files.files") == 1 })
	src.Collection("jobs").DeleteOne(ctx, bson.D{{Key: "_id", Value: "j1"}})
	waitFor("delete", func() bool { return count(t, dst, "jobs") == 0 })
	if count(t, dst, "jobs_deploycheck") != 0 {
		t.Error("collection de contrôle répliquée")
	}
	cancel()
	<-done

	insert(t, src, "notes", bson.D{{Key: "_id", Value: "n1"}})
	cancel, done = start()
	defer func() { cancel(); <-done }()
	waitFor("rattrapage", func() bool { return count(t, dst, "notes") == 1 })
}

// Fill complète sans rien remplacer ni supprimer : la copie d'Atlas des
// documents est ancienne, la base locale fait foi.
func TestFill_OnlyAddsWhatIsMissing(t *testing.T) {
	c := connect(t, "MONGO_LOCAL_URI")
	src, dst := freshDB(t, c, "jarvis_fill_test_src"), freshDB(t, c, "jarvis_fill_test_dst")
	ctx := context.Background()
	id := func(s string, v int) bson.D { return bson.D{{Key: "_id", Value: s}, {Key: "v", Value: v}} }
	insert(t, src, "jobs", id("A", 1), id("B", 1), id("C", 1))
	insert(t, dst, "jobs", id("B", 2), id("LOCAL", 2))
	for pass, want := range []int64{2, 0} {
		n, err := Fill(ctx, src, dst, []string{"jobs", "absente"}, 2)
		if err != nil || n != want {
			t.Fatalf("passe %d : %d ajoutés, %v ; want %d", pass, n, err, want)
		}
	}
	var b bson.M
	dst.Collection("jobs").FindOne(ctx, bson.D{{Key: "_id", Value: "B"}}).Decode(&b)
	if b["v"] != int32(2) || count(t, dst, "jobs") != 4 {
		t.Errorf("B = %v, %d documents", b, count(t, dst, "jobs"))
	}
}

// Une écriture dans une collection locale ne produit aucun événement.
func TestMongoOpener_LocalOnlyCollectionsAreSilent(t *testing.T) {
	c := connect(t, "MONGO_LOCAL_URI")
	db := freshDB(t, c, "jarvis_localonly_test")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := MongoOpener{DB: db, LocalOnly: []string{"jobs", "jobs_files.chunks"}}.Open(ctx, nil)
	if err != nil {
		t.Skipf("change streams indisponibles : %v", err)
	}
	defer s.Close(ctx)
	insert(t, db, "jobs", bson.D{{Key: "_id", Value: "j"}})
	insert(t, db, "jobs_files.chunks", bson.D{{Key: "_id", Value: "c"}})
	insert(t, db, "notes", bson.D{{Key: "_id", Value: "n"}})
	if !s.Next(ctx) {
		t.Fatal(s.Err())
	}
	if ev, err := DecodeEvent(s.Current()); err != nil || ev.Collection != "notes" {
		t.Errorf("premier événement : %+v, %v ; want notes", ev, err)
	}
}
