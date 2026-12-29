package assistant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// MongoPreferenceStore : les préférences de l'assistant dans une
// collection MongoDB. `_id` = environnement/user/identifiant : deux users
// peuvent avoir le même identifiant sans collision (l'identifiant seul est
// gardé dans pref_id).
type MongoPreferenceStore struct {
	Preferences *mongo.Collection
	scope       tenancy.Scope
}

func NewMongoPreferenceStore(ctx context.Context, uri, database, collection string) (*MongoPreferenceStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("assistant: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("assistant: ping mongodb: %w", err)
	}
	coll := client.Database(database).Collection(collection)
	if _, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "user_id", Value: 1}, {Key: "status", Value: 1}, {Key: "created_at", Value: 1}},
	}); err != nil {
		return nil, fmt.Errorf("assistant: index des préférences : %w", err)
	}
	return &MongoPreferenceStore{Preferences: coll, scope: tenancy.LocalScope()}, nil
}

func (s *MongoPreferenceStore) For(scope tenancy.Scope) PreferenceStore {
	c := *s
	c.scope = scope
	return &c
}

func (s *MongoPreferenceStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: mongo preferences: %w", err)
	}
	return nil
}

func (s *MongoPreferenceStore) owner() bson.M {
	return bson.M{"env_id": string(s.scope.Env), "user_id": string(s.scope.User)}
}

func (s *MongoPreferenceStore) key(id string) bson.M {
	k := s.owner()
	k["_id"] = string(s.scope.Env) + "/" + string(s.scope.User) + "/" + id
	return k
}

func (s *MongoPreferenceStore) Create(ctx context.Context, p Preference) error {
	if err := s.ensure(); err != nil {
		return err
	}
	doc := s.key(p.ID)
	doc["pref_id"], doc["text"], doc["status"] = p.ID, p.Text, string(p.Status)
	doc["conversation_id"], doc["reply_id"] = p.ConversationID, p.ReplyID
	doc["created_at"], doc["updated_at"] = p.CreatedAt, p.UpdatedAt
	if _, err := s.Preferences.InsertOne(ctx, doc); err != nil {
		return fmt.Errorf("assistant: enregistrer la préférence : %w", err)
	}
	return nil
}

func (s *MongoPreferenceStore) Get(ctx context.Context, id string) (Preference, bool, error) {
	if err := s.ensure(); err != nil {
		return Preference{}, false, err
	}
	var p Preference
	err := s.Preferences.FindOne(ctx, s.key(id)).Decode(&p)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Preference{}, false, nil
	}
	if err != nil {
		return Preference{}, false, fmt.Errorf("assistant: lire la préférence : %w", err)
	}
	return p, true, nil
}

func (s *MongoPreferenceStore) filter(q PreferenceQuery) bson.M {
	f := s.owner()
	if q.Status != "" {
		f["status"] = string(q.Status)
	}
	if q.ConversationID != "" {
		f["conversation_id"] = q.ConversationID
	}
	return f
}

func (s *MongoPreferenceStore) List(ctx context.Context, q PreferenceQuery) ([]Preference, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	cur, err := s.Preferences.Find(ctx, s.filter(q), options.Find().SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "pref_id", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("assistant: lister les préférences : %w", err)
	}
	var out []Preference
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("assistant: lire les préférences : %w", err)
	}
	return out, nil
}

func (s *MongoPreferenceStore) Count(ctx context.Context, status PreferenceStatus) (int, error) {
	if err := s.ensure(); err != nil {
		return 0, err
	}
	n, err := s.Preferences.CountDocuments(ctx, s.filter(PreferenceQuery{Status: status}))
	if err != nil {
		return 0, fmt.Errorf("assistant: compter les préférences : %w", err)
	}
	return int(n), nil
}

// update modifie une préférence au statut from.
func (s *MongoPreferenceStore) update(ctx context.Context, id string, from PreferenceStatus, set bson.M) error {
	if err := s.ensure(); err != nil {
		return err
	}
	f := s.key(id)
	f["status"] = string(from)
	res, err := s.Preferences.UpdateOne(ctx, f, bson.M{"$set": set})
	if err != nil {
		return fmt.Errorf("assistant: modifier la préférence : %w", err)
	}
	if res.MatchedCount == 0 {
		return ErrPreferenceNotFound
	}
	return nil
}

func (s *MongoPreferenceStore) Retain(ctx context.Context, id string, at time.Time) error {
	return s.update(ctx, id, PreferenceProposed, bson.M{"status": string(PreferenceRetained), "updated_at": at})
}

func (s *MongoPreferenceStore) SetText(ctx context.Context, id, text string, at time.Time) error {
	return s.update(ctx, id, PreferenceRetained, bson.M{"text": text, "updated_at": at})
}

func (s *MongoPreferenceStore) Delete(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Preferences.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("assistant: supprimer la préférence : %w", err)
	}
	if res.DeletedCount == 0 {
		return ErrPreferenceNotFound
	}
	return nil
}
