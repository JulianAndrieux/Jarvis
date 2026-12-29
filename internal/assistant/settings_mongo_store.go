package assistant

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// MongoSettingsStore : les réglages de l'assistant dans une collection
// MongoDB, un document par (environnement, user) — `_id` =
// environnement/user, l'unicité est garantie par la base.
type MongoSettingsStore struct {
	Settings *mongo.Collection
	scope    tenancy.Scope
}

func NewMongoSettingsStore(ctx context.Context, uri, database, collection string) (*MongoSettingsStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("assistant: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("assistant: ping mongodb: %w", err)
	}
	return &MongoSettingsStore{Settings: client.Database(database).Collection(collection), scope: tenancy.LocalScope()}, nil
}

func (s *MongoSettingsStore) For(scope tenancy.Scope) SettingsStore {
	c := *s
	c.scope = scope
	return &c
}

func (s *MongoSettingsStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: mongo settings: %w", err)
	}
	return nil
}

func (s *MongoSettingsStore) key() bson.M {
	return bson.M{"_id": string(s.scope.Env) + "/" + string(s.scope.User),
		"env_id": string(s.scope.Env), "user_id": string(s.scope.User)}
}

func (s *MongoSettingsStore) Get(ctx context.Context) (Settings, bool, error) {
	if err := s.ensure(); err != nil {
		return Settings{}, false, err
	}
	var v Settings
	err := s.Settings.FindOne(ctx, s.key()).Decode(&v)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, fmt.Errorf("assistant: lire les réglages : %w", err)
	}
	return v, true, nil
}

func (s *MongoSettingsStore) Set(ctx context.Context, v Settings) error {
	if err := s.ensure(); err != nil {
		return err
	}
	v.Env, v.User = s.scope.Env, s.scope.User
	doc := bson.M{"_id": string(s.scope.Env) + "/" + string(s.scope.User), "env_id": string(v.Env), "user_id": string(v.User),
		"mode": string(v.Mode), "model": v.Model, "updated_at": v.UpdatedAt}
	if _, err := s.Settings.ReplaceOne(ctx, s.key(), doc, options.Replace().SetUpsert(true)); err != nil {
		return fmt.Errorf("assistant: enregistrer les réglages : %w", err)
	}
	return nil
}
