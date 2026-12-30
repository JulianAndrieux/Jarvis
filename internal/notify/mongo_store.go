package notify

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

// MongoStore : événements et réglages dans deux collections MongoDB.
type MongoStore struct {
	Events       *mongo.Collection
	SettingsColl *mongo.Collection
	scope        tenancy.Scope
}

func NewMongoStore(ctx context.Context, uri, database, events, settings string) (*MongoStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("notify: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("notify: ping mongodb: %w", err)
	}
	db := client.Database(database)
	return &MongoStore{Events: db.Collection(events), SettingsColl: db.Collection(settings), scope: tenancy.LocalScope()}, nil
}

// EnsureIndexes : index de lecture et durée de vie des événements.
func (s *MongoStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.Events.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "user_id", Value: 1}, {Key: "at", Value: 1}}},
		{Keys: bson.D{{Key: "at", Value: 1}}, Options: options.Index().SetName("at_ttl").
			SetExpireAfterSeconds(int32(Retention / time.Second))},
	})
	if err != nil {
		return fmt.Errorf("notify: index : %w", err)
	}
	return nil
}

func (s *MongoStore) For(scope tenancy.Scope) Store {
	c := *s
	c.scope = scope
	return &c
}

func (s *MongoStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("notify: mongo: %w", err)
	}
	return nil
}

// filter reproduit Event.VisibleTo.
func (s *MongoStore) filter(since time.Time) bson.M {
	or := bson.A{bson.M{"user_id": "", "owner_only": bson.M{"$ne": true}}}
	if s.scope.User != "" {
		or = append(or, bson.M{"user_id": string(s.scope.User)})
	}
	if s.scope.IsOwner() {
		or = append(or, bson.M{"user_id": "", "owner_only": true})
	}
	f := bson.M{"env_id": string(s.scope.Env), "$or": or}
	if !since.IsZero() {
		f["at"] = bson.M{"$gte": since}
	}
	return f
}

func (s *MongoStore) Add(ctx context.Context, e Event) (Event, error) {
	if err := s.ensure(); err != nil {
		return Event{}, err
	}
	e = prepare(e, s.scope.Env)
	if _, err := s.Events.InsertOne(ctx, e); err != nil {
		return Event{}, fmt.Errorf("notify: enregistrer : %w", err)
	}
	return e, nil
}

func (s *MongoStore) find(ctx context.Context, since time.Time, limit int, dir int) ([]Event, error) {
	opts := options.Find().SetSort(bson.D{{Key: "at", Value: dir}, {Key: "_id", Value: dir}}).SetLimit(int64(clampLimit(limit)))
	cur, err := s.Events.Find(ctx, s.filter(since), opts)
	if err != nil {
		return nil, fmt.Errorf("notify: lire : %w", err)
	}
	var out []Event
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("notify: lire : %w", err)
	}
	for i := range out {
		out[i].At = out[i].At.UTC()
	}
	return out, nil
}

func (s *MongoStore) Since(ctx context.Context, since time.Time, limit int) ([]Event, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	return s.find(ctx, since.UTC().Truncate(time.Millisecond), limit, 1)
}

func (s *MongoStore) Recent(ctx context.Context, limit int) ([]Event, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	return s.find(ctx, time.Time{}, limit, -1)
}

func (s *MongoStore) id() string { return string(s.scope.Env) + "/" + string(s.scope.User) }

func (s *MongoStore) Settings(ctx context.Context) (Settings, bool, error) {
	if err := s.ensure(); err != nil {
		return Settings{}, false, err
	}
	var v Settings
	err := s.SettingsColl.FindOne(ctx, bson.M{"_id": s.id()}).Decode(&v)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, fmt.Errorf("notify: lire les réglages : %w", err)
	}
	return v, true, nil
}

func (s *MongoStore) SetSettings(ctx context.Context, v Settings) error {
	if err := s.ensure(); err != nil {
		return err
	}
	disabled := bson.A{}
	for _, c := range v.Disabled {
		disabled = append(disabled, string(c))
	}
	doc := bson.M{"_id": s.id(), "env_id": string(s.scope.Env), "user_id": string(s.scope.User),
		"disabled": disabled, "seen_at": v.SeenAt, "updated_at": v.UpdatedAt}
	if _, err := s.SettingsColl.ReplaceOne(ctx, bson.M{"_id": s.id()}, doc, options.Replace().SetUpsert(true)); err != nil {
		return fmt.Errorf("notify: enregistrer les réglages : %w", err)
	}
	return nil
}
