package dbsync

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Op : ce qu'un événement demande à la réplique.
type Op string

const (
	// OpUpsert : le document complet remplace celui de la réplique (insert,
	// update, replace — fullDocument: updateLookup).
	OpUpsert Op = "upsert"
	// OpDelete : le document disparaît de la réplique.
	OpDelete Op = "delete"
	// OpDrop : la collection disparaît.
	OpDrop Op = "drop"
	// OpRename : la collection change de nom (To).
	OpRename Op = "rename"
	// OpInvalidate : le flux est terminé, à rouvrir après ce jeton.
	OpInvalidate Op = "invalidate"
	// OpIgnore : rien à faire (dropDatabase, toujours suivi d'invalidate).
	OpIgnore Op = "ignore"
)

// Event : un événement du change stream, sous une forme neutre.
type Event struct {
	Op         Op
	Collection string
	// To : la collection de destination d'un rename.
	To string
	// ID : le _id du document, tel quel (un ObjectId reste un ObjectId).
	ID bson.RawValue
	// Doc : le document complet ; nil pour un update dont le document a été
	// supprimé entre-temps (le delete qui suit s'en charge).
	Doc bson.Raw
	// Token : le jeton de reprise de cet événement.
	Token bson.Raw
}

// DecodeEvent lit un événement au format du serveur.
func DecodeEvent(raw bson.Raw) (Event, error) {
	var ev Event
	if v, err := raw.LookupErr("_id"); err == nil {
		if doc, ok := v.DocumentOK(); ok {
			ev.Token = doc
		}
	}
	opv, err := raw.LookupErr("operationType")
	if err != nil {
		return ev, fmt.Errorf("dbsync: événement sans operationType")
	}
	op, _ := opv.StringValueOK()
	if v, err := raw.LookupErr("ns", "coll"); err == nil {
		ev.Collection, _ = v.StringValueOK()
	}
	if v, err := raw.LookupErr("documentKey", "_id"); err == nil {
		ev.ID = v
	}
	switch op {
	case "insert", "update", "replace":
		ev.Op = OpUpsert
		if v, err := raw.LookupErr("fullDocument"); err == nil {
			if doc, ok := v.DocumentOK(); ok {
				ev.Doc = doc
			}
		}
	case "delete":
		ev.Op = OpDelete
	case "drop":
		ev.Op = OpDrop
	case "rename":
		ev.Op = OpRename
		if v, err := raw.LookupErr("to", "coll"); err == nil {
			ev.To, _ = v.StringValueOK()
		}
		if ev.To == "" {
			return ev, fmt.Errorf("dbsync: rename de %s sans destination", ev.Collection)
		}
	case "invalidate":
		ev.Op = OpInvalidate
	case "dropDatabase":
		ev.Op = OpIgnore
	default:
		return ev, fmt.Errorf("dbsync: type d'événement inconnu %q (collection %q)", op, ev.Collection)
	}
	return ev, nil
}

// Target : la réplique, où les événements sont appliqués. Chaque opération
// est idempotente : rejouer un événement donne le même état.
type Target interface {
	Replace(ctx context.Context, coll string, id bson.RawValue, doc bson.Raw) error
	Delete(ctx context.Context, coll string, id bson.RawValue) error
	DropCollection(ctx context.Context, coll string) error
	RenameCollection(ctx context.Context, from, to string) error
}

// Apply applique un événement sur la réplique. Une collection non répliquée
// est ignorée.
func Apply(ctx context.Context, t Target, ev Event) error {
	switch ev.Op {
	case OpIgnore, OpInvalidate:
		return nil
	case OpRename:
		switch {
		case !Replicated(ev.Collection):
			return nil
		case !Replicated(ev.To):
			// Sortie du périmètre : elle disparaît de la réplique.
			return t.DropCollection(ctx, ev.Collection)
		default:
			return t.RenameCollection(ctx, ev.Collection, ev.To)
		}
	}
	if !Replicated(ev.Collection) {
		return nil
	}
	switch ev.Op {
	case OpUpsert:
		if ev.Doc == nil {
			return nil
		}
		return t.Replace(ctx, ev.Collection, ev.ID, ev.Doc)
	case OpDelete:
		return t.Delete(ctx, ev.Collection, ev.ID)
	case OpDrop:
		return t.DropCollection(ctx, ev.Collection)
	}
	return fmt.Errorf("dbsync: opération %q non prise en charge", ev.Op)
}

// MongoTarget : la réplique sur un vrai serveur (Atlas).
type MongoTarget struct {
	DB *mongo.Database
}

func (m MongoTarget) Replace(ctx context.Context, coll string, id bson.RawValue, doc bson.Raw) error {
	_, err := m.DB.Collection(coll).ReplaceOne(ctx, bson.D{{Key: "_id", Value: id}}, doc, options.Replace().SetUpsert(true))
	return err
}

func (m MongoTarget) Delete(ctx context.Context, coll string, id bson.RawValue) error {
	_, err := m.DB.Collection(coll).DeleteOne(ctx, bson.D{{Key: "_id", Value: id}})
	return err
}

func (m MongoTarget) DropCollection(ctx context.Context, coll string) error {
	return m.DB.Collection(coll).Drop(ctx)
}

func (m MongoTarget) RenameCollection(ctx context.Context, from, to string) error {
	name := m.DB.Name()
	err := m.DB.Client().Database("admin").RunCommand(ctx, bson.D{
		{Key: "renameCollection", Value: name + "." + from},
		{Key: "to", Value: name + "." + to},
		{Key: "dropTarget", Value: true},
	}).Err()
	var ce mongo.CommandError
	if errors.As(err, &ce) && ce.Code == 26 { // NamespaceNotFound : rien à renommer
		return nil
	}
	return err
}

// FakeTarget : une réplique en mémoire, pour les tests.
type FakeTarget struct {
	mu    sync.Mutex
	colls map[string]map[string]bson.Raw
}

// NewFakeTarget : une réplique vide.
func NewFakeTarget() *FakeTarget {
	return &FakeTarget{colls: map[string]map[string]bson.Raw{}}
}

func rawKey(id bson.RawValue) string {
	return string(rune(id.Type)) + string(id.Value)
}

func (f *FakeTarget) Replace(_ context.Context, coll string, id bson.RawValue, doc bson.Raw) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.colls[coll] == nil {
		f.colls[coll] = map[string]bson.Raw{}
	}
	f.colls[coll][rawKey(id)] = append(bson.Raw(nil), doc...)
	return nil
}

func (f *FakeTarget) Delete(_ context.Context, coll string, id bson.RawValue) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.colls[coll], rawKey(id))
	return nil
}

func (f *FakeTarget) DropCollection(_ context.Context, coll string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.colls, coll)
	return nil
}

func (f *FakeTarget) RenameCollection(_ context.Context, from, to string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if docs, ok := f.colls[from]; ok {
		f.colls[to] = docs
		delete(f.colls, from)
	}
	return nil
}

// Doc : le document d'identifiant id (nil s'il n'existe pas).
func (f *FakeTarget) Doc(coll string, id any) bson.Raw {
	t, v, err := bson.MarshalValue(id)
	if err != nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.colls[coll][rawKey(bson.RawValue{Type: t, Value: v})]
}

// Len : le nombre de documents de la collection.
func (f *FakeTarget) Len(coll string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.colls[coll])
}
