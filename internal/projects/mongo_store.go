package projects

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

// MongoStore : projets et rattachements dans deux collections MongoDB.
// L'identifiant d'un document est préfixé par l'environnement
// (« <env>/<id> ») : deux environnements peuvent avoir le même identifiant
// de projet sans collision, et l'unicité d'un rattachement est garantie par
// la base elle-même.
type MongoStore struct {
	Projects *mongo.Collection
	Links    *mongo.Collection
	scope    tenancy.Scope
}

func NewMongoStore(ctx context.Context, uri, database, projectsCollection, linksCollection string) (*MongoStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("projets: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("projets: ping mongodb: %w", err)
	}
	db := client.Database(database)
	return &MongoStore{Projects: db.Collection(projectsCollection), Links: db.Collection(linksCollection), scope: tenancy.System(tenancy.Local)}, nil
}

// EnsureIndexes : recherche des rattachements par projet, et par élément
// (« de quels projets fait partie cette note ? »).
func (s *MongoStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.Links.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "project_id", Value: 1}}, Options: options.Index().SetName("env_project")},
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "kind", Value: 1}, {Key: "target", Value: 1}}, Options: options.Index().SetName("env_kind_target")},
	})
	if err != nil {
		return fmt.Errorf("projets: index : %w", err)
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
		return fmt.Errorf("projets: mongo: %w", err)
	}
	return nil
}

func (s *MongoStore) env() string         { return string(s.scope.Env) }
func (s *MongoStore) id(id string) string { return s.env() + "/" + id }
func (s *MongoStore) key(id string) bson.M {
	return bson.M{"_id": s.id(id), "env_id": s.env()}
}

type projectDoc struct {
	Key     string `bson:"_id"`
	Project `bson:",inline"`
}

type linkDoc struct {
	Key  string `bson:"_id"`
	Link `bson:",inline"`
}

func (s *MongoStore) CreateProject(ctx context.Context, p Project) error {
	if err := s.ensure(); err != nil {
		return err
	}
	p.Env = s.scope.Env
	if p.Version < 1 {
		p.Version = 1
	}
	if _, err := s.Projects.InsertOne(ctx, projectDoc{Key: s.id(p.ID), Project: p}); err != nil {
		return fmt.Errorf("projets: créer %s : %w", p.ID, err)
	}
	return nil
}

func (s *MongoStore) GetProject(ctx context.Context, id string) (Project, bool, error) {
	if err := s.ensure(); err != nil {
		return Project{}, false, err
	}
	var d projectDoc
	err := s.Projects.FindOne(ctx, s.key(id)).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Project{}, false, nil
	}
	if err != nil {
		return Project{}, false, fmt.Errorf("projets: lire %s : %w", id, err)
	}
	return d.Project, true, nil
}

func (s *MongoStore) ListProjects(ctx context.Context) ([]Project, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	cur, err := s.Projects.Find(ctx, bson.M{"env_id": s.env()}, options.Find().SetLimit(1000))
	if err != nil {
		return nil, fmt.Errorf("projets: lister : %w", err)
	}
	var docs []projectDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("projets: lister : %w", err)
	}
	out := make([]Project, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.Project)
	}
	// Tri en Go : sans casse, et la collection est petite.
	SortProjects(out)
	return out, nil
}

func (s *MongoStore) SetProjectText(ctx context.Context, id string, f Field, value string, at time.Time) error {
	if err := s.ensure(); err != nil {
		return err
	}
	if !ValidField(f) {
		return fmt.Errorf("%w : %s", ErrInvalidField, f)
	}
	res, err := s.Projects.UpdateOne(ctx, s.key(id), bson.M{
		"$set": bson.M{string(f): value, "updated_at": at},
		"$inc": bson.M{"version": 1},
	})
	if err != nil {
		return fmt.Errorf("projets: modifier %s : %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	return nil
}

func (s *MongoStore) DeleteProject(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Projects.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("projets: supprimer %s : %w", id, err)
	}
	if res.DeletedCount == 0 {
		return fmt.Errorf("%w : projet %s", ErrNotFound, id)
	}
	if _, err := s.Links.DeleteMany(ctx, bson.M{"env_id": s.env(), "project_id": id}); err != nil {
		return fmt.Errorf("projets: rattachements de %s : %w", id, err)
	}
	return nil
}

func (s *MongoStore) AddLink(ctx context.Context, l Link) error {
	if err := s.ensure(); err != nil {
		return err
	}
	l.ID = LinkID(l.ProjectID, l.Kind, l.Target)
	l.Env = s.scope.Env
	_, err := s.Links.InsertOne(ctx, linkDoc{Key: s.id(l.ID), Link: l})
	if mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("%w : %s", ErrLinkExists, l.ID)
	}
	if err != nil {
		return fmt.Errorf("projets: rattacher %s : %w", l.ID, err)
	}
	return nil
}

func (s *MongoStore) RemoveLink(ctx context.Context, projectID string, kind LinkKind, target string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	id := LinkID(projectID, kind, target)
	res, err := s.Links.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("projets: détacher %s : %w", id, err)
	}
	if res.DeletedCount == 0 {
		return fmt.Errorf("%w : rattachement %s", ErrNotFound, id)
	}
	return nil
}

func (s *MongoStore) ListLinks(ctx context.Context, q LinkQuery) ([]Link, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	filter := bson.M{"env_id": s.env()}
	if q.ProjectID != "" {
		filter["project_id"] = q.ProjectID
	}
	if q.Kind != "" {
		filter["kind"] = string(q.Kind)
	}
	if q.Target != "" {
		filter["target"] = q.Target
	}
	cur, err := s.Links.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "created_at", Value: -1}, {Key: "link_id", Value: 1}}).
		SetLimit(MaxLinksPerProject*2))
	if err != nil {
		return nil, fmt.Errorf("projets: rattachements : %w", err)
	}
	var docs []linkDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, fmt.Errorf("projets: rattachements : %w", err)
	}
	out := make([]Link, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.Link)
	}
	return out, nil
}
