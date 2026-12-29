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

// MongoScheduleStore : les consignes planifiées dans une collection
// MongoDB, un document par consigne. Chaque filtre porte l'environnement et
// le user : la consigne d'un autre ne correspond à aucune requête.
type MongoScheduleStore struct {
	Schedules *mongo.Collection
	scope     tenancy.Scope
}

func NewMongoScheduleStore(ctx context.Context, uri, database, collection string) (*MongoScheduleStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("assistant: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("assistant: ping mongodb: %w", err)
	}
	col := client.Database(database).Collection(collection)
	if _, err := col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "active", Value: 1}, {Key: "next_run", Value: 1}}},
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "user_id", Value: 1}}},
	}); err != nil {
		return nil, fmt.Errorf("assistant: index des consignes : %w", err)
	}
	return &MongoScheduleStore{Schedules: col, scope: tenancy.LocalScope()}, nil
}

func (s *MongoScheduleStore) For(scope tenancy.Scope) ScheduleStore {
	c := *s
	c.scope = scope
	return &c
}

// Directory : la vue du planificateur (cf. ScheduleDirectory).
func (s *MongoScheduleStore) Directory() ScheduleDirectory {
	return mongoScheduleDirectory{s.Schedules}
}

func (s *MongoScheduleStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("assistant: mongo schedules: %w", err)
	}
	return nil
}

func (s *MongoScheduleStore) owner() bson.M {
	return bson.M{"env_id": string(s.scope.Env), "user_id": string(s.scope.User)}
}

func (s *MongoScheduleStore) key(id string) bson.M {
	k := s.owner()
	k["_id"] = id
	return k
}

func (s *MongoScheduleStore) CreateSchedule(ctx context.Context, sc Schedule) error {
	if err := s.ensure(); err != nil {
		return err
	}
	n, err := s.Schedules.CountDocuments(ctx, s.owner())
	if err != nil {
		return fmt.Errorf("assistant: compter les consignes : %w", err)
	}
	if n >= MaxSchedulesPerUser {
		return ErrTooManySchedules
	}
	sc = normalizeSchedule(sc)
	sc.Env, sc.User = s.scope.Env, s.scope.User
	if _, err := s.Schedules.InsertOne(ctx, sc); err != nil {
		return fmt.Errorf("assistant: créer la consigne %s : %w", sc.ID, err)
	}
	return nil
}

func (s *MongoScheduleStore) GetSchedule(ctx context.Context, id string) (Schedule, bool, error) {
	if err := s.ensure(); err != nil {
		return Schedule{}, false, err
	}
	var sc Schedule
	err := s.Schedules.FindOne(ctx, s.key(id)).Decode(&sc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Schedule{}, false, nil
	}
	if err != nil {
		return Schedule{}, false, fmt.Errorf("assistant: lire la consigne %s : %w", id, err)
	}
	return normalizeSchedule(sc), true, nil
}

func (s *MongoScheduleStore) ListSchedules(ctx context.Context) ([]Schedule, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	cur, err := s.Schedules.Find(ctx, s.owner(), options.Find().
		SetSort(bson.D{{Key: "created_at", Value: 1}, {Key: "_id", Value: 1}}).
		SetLimit(MaxSchedulesPerUser*2))
	if err != nil {
		return nil, fmt.Errorf("assistant: lister les consignes : %w", err)
	}
	var out []Schedule
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("assistant: lister les consignes : %w", err)
	}
	for i := range out {
		out[i] = normalizeSchedule(out[i])
	}
	return out, nil
}

func (s *MongoScheduleStore) set(ctx context.Context, id string, fields bson.M) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Schedules.UpdateOne(ctx, s.key(id), bson.M{"$set": fields})
	if err != nil {
		return fmt.Errorf("assistant: consigne %s : %w", id, err)
	}
	if res.MatchedCount == 0 {
		return notFoundSchedule(id)
	}
	return nil
}

func (s *MongoScheduleStore) UpdateSchedule(ctx context.Context, sc Schedule) error {
	sc = normalizeSchedule(sc)
	return s.set(ctx, sc.ID, bson.M{
		"text": sc.Text, "title": sc.Title, "freq": sc.Freq, "active": sc.Active,
		"next_run": sc.NextRun, "retry_slot": sc.RetrySlot, "updated_at": sc.UpdatedAt,
	})
}

func (s *MongoScheduleStore) DeleteSchedule(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Schedules.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("assistant: supprimer la consigne %s : %w", id, err)
	}
	if res.DeletedCount == 0 {
		return notFoundSchedule(id)
	}
	return nil
}

func (s *MongoScheduleStore) Claim(ctx context.Context, id string, expect, next, retrySlot time.Time) (bool, error) {
	if err := s.ensure(); err != nil {
		return false, err
	}
	filter := s.key(id)
	filter["next_run"] = storedTime(expect)
	res, err := s.Schedules.UpdateOne(ctx, filter, bson.M{"$set": bson.M{
		"next_run": storedTime(next), "retry_slot": storedTime(retrySlot),
	}})
	if err != nil {
		return false, fmt.Errorf("assistant: réserver la consigne %s : %w", id, err)
	}
	return res.MatchedCount == 1, nil
}

func (s *MongoScheduleStore) SetLastRun(ctx context.Context, id string, run ScheduleRun) error {
	run.At, run.Slot = storedTime(run.At), storedTime(run.Slot)
	return s.set(ctx, id, bson.M{"last_run": run})
}

func (s *MongoScheduleStore) SetConversation(ctx context.Context, id, conversationID string) error {
	return s.set(ctx, id, bson.M{"conversation_id": conversationID})
}

func (s *MongoScheduleStore) MarkSeen(ctx context.Context, id string, at time.Time) error {
	return s.set(ctx, id, bson.M{"seen_at": storedTime(at)})
}

type mongoScheduleDirectory struct{ col *mongo.Collection }

func (d mongoScheduleDirectory) Due(ctx context.Context, now time.Time) ([]ScheduleRef, error) {
	cur, err := d.col.Find(ctx, bson.M{
		"active":   true,
		"next_run": bson.M{"$lte": now, "$gt": time.Time{}},
	}, options.Find().SetProjection(bson.M{"env_id": 1, "user_id": 1, "next_run": 1}).
		SetSort(bson.D{{Key: "next_run", Value: 1}, {Key: "_id", Value: 1}}).
		SetLimit(500))
	if err != nil {
		return nil, fmt.Errorf("assistant: consignes échues : %w", err)
	}
	var docs []Schedule
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("assistant: consignes échues : %w", err)
	}
	out := make([]ScheduleRef, 0, len(docs))
	for _, sc := range docs {
		out = append(out, ScheduleRef{Env: sc.Env, User: sc.User, ID: sc.ID, NextRun: storedTime(sc.NextRun)})
	}
	return out, nil
}
