package dbsync

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// State : où en est la réplication. Enregistré dans la base locale après
// chaque événement appliqué.
type State struct {
	// ResumeToken : le jeton du dernier événement appliqué (ou du point de
	// départ, après une convergence complète).
	ResumeToken bson.Raw `bson:"resume_token,omitempty"`
	// SeededAt : quand la base locale a été initialisée depuis Atlas.
	SeededAt      time.Time `bson:"seeded_at,omitempty"`
	LastAppliedAt time.Time `bson:"last_applied_at,omitempty"`
	Applied       int64     `bson:"applied"`
}

// StateStore : où l'état de la réplication est gardé.
type StateStore interface {
	// Load rend nil, nil si aucun état n'a encore été enregistré.
	Load(ctx context.Context) (*State, error)
	Save(ctx context.Context, st State) error
}

const stateID = "replicator"

// MongoStateStore : l'état dans une collection de la base locale (jamais
// répliquée, cf. Replicated).
type MongoStateStore struct {
	Coll *mongo.Collection
}

// NewMongoStateStore : l'état dans db/StateCollection.
func NewMongoStateStore(db *mongo.Database) MongoStateStore {
	return MongoStateStore{Coll: db.Collection(StateCollection)}
}

func (m MongoStateStore) Load(ctx context.Context) (*State, error) {
	var st State
	err := m.Coll.FindOne(ctx, bson.D{{Key: "_id", Value: stateID}}).Decode(&st)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

func (m MongoStateStore) Save(ctx context.Context, st State) error {
	doc := bson.D{
		{Key: "_id", Value: stateID},
		{Key: "applied", Value: st.Applied},
	}
	if len(st.ResumeToken) > 0 {
		doc = append(doc, bson.E{Key: "resume_token", Value: st.ResumeToken})
	}
	if !st.SeededAt.IsZero() {
		doc = append(doc, bson.E{Key: "seeded_at", Value: st.SeededAt})
	}
	if !st.LastAppliedAt.IsZero() {
		doc = append(doc, bson.E{Key: "last_applied_at", Value: st.LastAppliedAt})
	}
	_, err := m.Coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: stateID}}, doc, options.Replace().SetUpsert(true))
	return err
}

// FakeStateStore : l'état en mémoire.
type FakeStateStore struct {
	mu sync.Mutex
	st *State
}

func (f *FakeStateStore) Load(context.Context) (*State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.st == nil {
		return nil, nil
	}
	c := *f.st
	c.ResumeToken = append(bson.Raw(nil), f.st.ResumeToken...)
	return &c, nil
}

func (f *FakeStateStore) Save(_ context.Context, st State) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	st.ResumeToken = append(bson.Raw(nil), st.ResumeToken...)
	f.st = &st
	return nil
}
