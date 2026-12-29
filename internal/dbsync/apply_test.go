package dbsync

import (
	"context"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// rawEvent construit un événement au format du serveur (change stream).
func rawEvent(t *testing.T, op, coll string, id any, full any, extra bson.D) bson.Raw {
	t.Helper()
	ev := bson.D{
		{Key: "_id", Value: bson.D{{Key: "_data", Value: "token-" + op + "-" + coll}}},
		{Key: "operationType", Value: op},
	}
	if coll != "" {
		ev = append(ev, bson.E{Key: "ns", Value: bson.D{{Key: "db", Value: "jarvis"}, {Key: "coll", Value: coll}}})
	}
	if id != nil {
		ev = append(ev, bson.E{Key: "documentKey", Value: bson.D{{Key: "_id", Value: id}}})
	}
	if full != nil {
		ev = append(ev, bson.E{Key: "fullDocument", Value: full})
	}
	ev = append(ev, extra...)
	raw, err := bson.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustDecode(t *testing.T, raw bson.Raw) Event {
	t.Helper()
	ev, err := DecodeEvent(raw)
	if err != nil {
		t.Fatalf("DecodeEvent: %v", err)
	}
	return ev
}

func TestDecodeEvent_InsertUpdateReplace(t *testing.T) {
	for _, op := range []string{"insert", "update", "replace"} {
		ev := mustDecode(t, rawEvent(t, op, "jobs", "j1", bson.D{{Key: "_id", Value: "j1"}, {Key: "status", Value: "done"}}, nil))
		if ev.Op != OpUpsert || ev.Collection != "jobs" {
			t.Errorf("%s: got %+v", op, ev)
		}
		if ev.ID.StringValue() != "j1" {
			t.Errorf("%s: id = %v", op, ev.ID)
		}
		if ev.Doc.Lookup("status").StringValue() != "done" {
			t.Errorf("%s: doc = %v", op, ev.Doc)
		}
		if len(ev.Token) == 0 || !strings.Contains(ev.Token.String(), "token-"+op) {
			t.Errorf("%s: token = %v", op, ev.Token)
		}
	}
}

// Un update dont le document a été supprimé entre-temps n'a pas de
// fullDocument : rien à écrire, le delete qui suit s'en chargera.
func TestDecodeEvent_UpdateWithoutDocument(t *testing.T) {
	ev := mustDecode(t, rawEvent(t, "update", "jobs", "j1", nil, nil))
	if ev.Op != OpUpsert || ev.Doc != nil {
		t.Errorf("got %+v", ev)
	}
}

func TestDecodeEvent_DeleteDropRenameInvalidate(t *testing.T) {
	if ev := mustDecode(t, rawEvent(t, "delete", "jobs", "j1", nil, nil)); ev.Op != OpDelete || ev.ID.StringValue() != "j1" {
		t.Errorf("delete: %+v", ev)
	}
	if ev := mustDecode(t, rawEvent(t, "drop", "jobs", nil, nil, nil)); ev.Op != OpDrop || ev.Collection != "jobs" {
		t.Errorf("drop: %+v", ev)
	}
	to := bson.D{{Key: "to", Value: bson.D{{Key: "db", Value: "jarvis"}, {Key: "coll", Value: "jobs2"}}}}
	if ev := mustDecode(t, rawEvent(t, "rename", "jobs", nil, nil, to)); ev.Op != OpRename || ev.Collection != "jobs" || ev.To != "jobs2" {
		t.Errorf("rename: %+v", ev)
	}
	if ev := mustDecode(t, rawEvent(t, "invalidate", "", nil, nil, nil)); ev.Op != OpInvalidate {
		t.Errorf("invalidate: %+v", ev)
	}
	if ev := mustDecode(t, rawEvent(t, "dropDatabase", "", nil, nil, nil)); ev.Op != OpIgnore {
		t.Errorf("dropDatabase: %+v", ev)
	}
}

func TestDecodeEvent_UnknownTypeNamed(t *testing.T) {
	_, err := DecodeEvent(rawEvent(t, "teleport", "jobs", nil, nil, nil))
	if err == nil || !strings.Contains(err.Error(), "teleport") {
		t.Errorf("err = %v, want an error naming the type", err)
	}
}

// Les _id ne sont jamais reconvertis : un ObjectId (GridFS) reste un ObjectId.
func TestDecodeEvent_ObjectIDKept(t *testing.T) {
	oid := bson.NewObjectID()
	ev := mustDecode(t, rawEvent(t, "insert", "jobs_files.files", oid, bson.D{{Key: "_id", Value: oid}}, nil))
	if got, ok := ev.ID.ObjectIDOK(); !ok || got != oid {
		t.Errorf("id = %v, want ObjectId %v", ev.ID, oid)
	}
}

func apply(t *testing.T, target Target, raw bson.Raw) {
	t.Helper()
	if err := Apply(context.Background(), target, mustDecode(t, raw)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
}

func TestApply_InsertUpdateDelete(t *testing.T) {
	ft := NewFakeTarget()
	apply(t, ft, rawEvent(t, "insert", "jobs", "j1", bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 1}}, nil))
	apply(t, ft, rawEvent(t, "update", "jobs", "j1", bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 2}}, nil))
	doc := ft.Doc("jobs", "j1")
	if doc == nil || doc.Lookup("v").Int32() != 2 {
		t.Fatalf("doc = %v, want v=2", doc)
	}
	// Rejoué : même état (idempotence).
	apply(t, ft, rawEvent(t, "update", "jobs", "j1", bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 2}}, nil))
	if ft.Len("jobs") != 1 {
		t.Errorf("len = %d", ft.Len("jobs"))
	}
	apply(t, ft, rawEvent(t, "delete", "jobs", "j1", nil, nil))
	apply(t, ft, rawEvent(t, "delete", "jobs", "j1", nil, nil))
	if ft.Doc("jobs", "j1") != nil {
		t.Error("document toujours là après delete")
	}
}

func TestApply_UpdateWithoutDocumentDoesNothing(t *testing.T) {
	ft := NewFakeTarget()
	apply(t, ft, rawEvent(t, "insert", "jobs", "j1", bson.D{{Key: "_id", Value: "j1"}, {Key: "v", Value: 1}}, nil))
	apply(t, ft, rawEvent(t, "update", "jobs", "j1", nil, nil))
	if doc := ft.Doc("jobs", "j1"); doc == nil || doc.Lookup("v").Int32() != 1 {
		t.Errorf("doc = %v", doc)
	}
}

func TestApply_DropAndRename(t *testing.T) {
	ft := NewFakeTarget()
	apply(t, ft, rawEvent(t, "insert", "a", "x", bson.D{{Key: "_id", Value: "x"}}, nil))
	apply(t, ft, rawEvent(t, "insert", "b", "y", bson.D{{Key: "_id", Value: "y"}}, nil))
	apply(t, ft, rawEvent(t, "drop", "a", nil, nil, nil))
	if ft.Len("a") != 0 {
		t.Error("a pas vidée")
	}
	apply(t, ft, rawEvent(t, "rename", "b", nil, nil, bson.D{{Key: "to", Value: bson.D{{Key: "coll", Value: "c"}}}}))
	if ft.Len("b") != 0 || ft.Doc("c", "y") == nil {
		t.Errorf("rename: b=%d, c/y=%v", ft.Len("b"), ft.Doc("c", "y"))
	}
	// Renommée vers une collection de contrôle : elle disparaît de la réplique.
	apply(t, ft, rawEvent(t, "rename", "c", nil, nil, bson.D{{Key: "to", Value: bson.D{{Key: "coll", Value: "c_check"}}}}))
	if ft.Len("c") != 0 || ft.Len("c_check") != 0 {
		t.Errorf("rename vers contrôle: c=%d, c_check=%d", ft.Len("c"), ft.Len("c_check"))
	}
}

func TestApply_NonReplicatedIgnored(t *testing.T) {
	ft := NewFakeTarget()
	apply(t, ft, rawEvent(t, "insert", "jobs_deploycheck", "j1", bson.D{{Key: "_id", Value: "j1"}}, nil))
	apply(t, ft, rawEvent(t, "insert", "_jarvis_sync", "replicator", bson.D{{Key: "_id", Value: "replicator"}}, nil))
	if ft.Len("jobs_deploycheck") != 0 || ft.Len("_jarvis_sync") != 0 {
		t.Error("collection non répliquée écrite sur la cible")
	}
}
