package tickets

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// MongoStore persiste les tickets dans une collection MongoDB.
type MongoStore struct {
	Collection *mongo.Collection
}

func NewMongoStore(ctx context.Context, uri, database, collection string) (*MongoStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("tickets: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("tickets: ping mongodb: %w", err)
	}
	return &MongoStore{Collection: client.Database(database).Collection(collection)}, nil
}

func (s *MongoStore) Create(ctx context.Context, t Ticket) error {
	if _, err := s.Collection.InsertOne(ctx, t); err != nil {
		return fmt.Errorf("tickets: create %s: %w", t.ID, err)
	}
	return nil
}

func (s *MongoStore) Get(ctx context.Context, id string) (Ticket, bool, error) {
	var t Ticket
	err := s.Collection.FindOne(ctx, bson.M{"_id": id}).Decode(&t)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Ticket{}, false, nil
	}
	if err != nil {
		return Ticket{}, false, fmt.Errorf("tickets: get %s: %w", id, err)
	}
	return t, true, nil
}

func (s *MongoStore) Update(ctx context.Context, t Ticket) error {
	set := bson.M{
		"title": t.Title, "need": t.Need, "acceptance": t.Acceptance,
		"status": t.Status, "plan": t.Plan, "updated_at": time.Now(),
		"branch": t.Branch, "diff": t.Diff, "report": t.Report, "pushed": t.Pushed,
		"changed_files": t.ChangedFiles,
		"review":        t.Review, "agent": t.Agent,
		"paused_stage": t.PausedStage, "paused_feedback": t.PausedFeedback,
	}
	update := bson.M{"$set": set}
	if t.ResumeAt.IsZero() {
		update["$unset"] = bson.M{"resume_at": ""}
	} else {
		set["resume_at"] = t.ResumeAt
	}
	res, err := s.Collection.UpdateByID(ctx, t.ID, update)
	if err != nil {
		return fmt.Errorf("tickets: update %s: %w", t.ID, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("tickets: update %s: not found", t.ID)
	}
	return nil
}

func (s *MongoStore) List(ctx context.Context, status Status) ([]Ticket, error) {
	filter := bson.M{}
	if status != "" {
		filter["status"] = status
	}
	// Le fil peut être long : pas chargé pour une liste.
	opts := options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetProjection(bson.M{"events": 0, "diff": 0, "report": 0}).SetLimit(MaxList)
	cur, err := s.Collection.Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("tickets: list: %w", err)
	}
	var out []Ticket
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("tickets: list: %w", err)
	}
	return out, nil
}

func (s *MongoStore) HasTitlePrefix(ctx context.Context, prefix string) (bool, error) {
	filter := bson.M{"title": bson.M{"$regex": "^" + regexp.QuoteMeta(prefix)}}
	n, err := s.Collection.CountDocuments(ctx, filter, options.Count().SetLimit(1))
	if err != nil {
		return false, fmt.Errorf("tickets: title prefix: %w", err)
	}
	return n > 0, nil
}

func (s *MongoStore) AppendEvent(ctx context.Context, id string, e Event) error {
	res, err := s.Collection.UpdateByID(ctx, id, bson.M{"$push": bson.M{"events": e}, "$set": bson.M{"updated_at": time.Now()}})
	if err != nil {
		return fmt.Errorf("tickets: append event %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("tickets: append event %s: not found", id)
	}
	return nil
}

func (s *MongoStore) SetDeployStarted(ctx context.Context, id string, at time.Time) error {
	update := bson.M{"$set": bson.M{"deploy_started_at": at, "updated_at": time.Now()}}
	if at.IsZero() {
		update = bson.M{"$unset": bson.M{"deploy_started_at": ""}, "$set": bson.M{"updated_at": time.Now()}}
	}
	res, err := s.Collection.UpdateByID(ctx, id, update)
	if err != nil {
		return fmt.Errorf("tickets: set deploy started %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("tickets: set deploy started %s: not found", id)
	}
	return nil
}

// SetKind : écriture ciblée du type ; Update ne l'écrit jamais (kind est
// absent de son $set).
func (s *MongoStore) SetKind(ctx context.Context, id string, k Kind) error {
	update := bson.M{"$set": bson.M{"kind": k, "updated_at": time.Now()}}
	if k == "" {
		update = bson.M{"$unset": bson.M{"kind": ""}, "$set": bson.M{"updated_at": time.Now()}}
	}
	res, err := s.Collection.UpdateByID(ctx, id, update)
	if err != nil {
		return fmt.Errorf("tickets: set kind %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("tickets: set kind %s: not found", id)
	}
	return nil
}

func (s *MongoStore) Delete(ctx context.Context, id string) error {
	res, err := s.Collection.DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return fmt.Errorf("tickets: delete %s: %w", id, err)
	}
	if res.DeletedCount == 0 {
		return fmt.Errorf("tickets: delete %s: not found", id)
	}
	return nil
}
