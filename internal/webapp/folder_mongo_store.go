package webapp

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

// MongoFolderStore : FolderStore sur une collection MongoDB (une par
// instance, cloisonnée par env_id comme les jobs). L'unicité d'un nom
// parmi ses frères est garantie par un index unique
// {env_id, parent_id, name_key} (EnsureIndexes) — deux imports simultanés
// ne peuvent pas créer deux fois « /Factures ».
type MongoFolderStore struct {
	Collection *mongo.Collection
	scope      tenancy.Scope
}

// NewMongoFolderStore : la collection collection de db, scopée sur
// tenancy.Local (comme NewMongoStore).
func NewMongoFolderStore(db *mongo.Database, collection string) *MongoFolderStore {
	return &MongoFolderStore{
		Collection: db.Collection(collection),
		scope:      tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner},
	}
}

func (s *MongoFolderStore) For(scope tenancy.Scope) FolderStore {
	c := *s
	c.scope = scope
	return &c
}

func (s *MongoFolderStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("webapp: mongo folders: %w", err)
	}
	return nil
}

// key : le filtre d'un dossier précis. La clé primaire est préfixée par
// l'environnement (mongoFolderID) : deux environnements peuvent porter le
// même identifiant sans collision, et un filtre mal scopé ne retombe
// jamais sur le dossier d'un autre.
func (s *MongoFolderStore) key(id string) bson.M {
	return bson.M{"_id": mongoFolderID(s.scope.Env, id), "env_id": string(s.scope.Env)}
}

func mongoFolderID(env tenancy.EnvID, id string) string { return string(env) + "/" + id }

// EnsureIndexes crée l'index d'unicité des noms. Idempotent.
func (s *MongoFolderStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.Collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "env_id", Value: 1}, {Key: "parent_id", Value: 1}, {Key: "name_key", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("folder_unique_name"),
	})
	if err != nil {
		return fmt.Errorf("webapp: mongo folders: index: %w", err)
	}
	return nil
}

type mongoFolderDoc struct {
	Key       string    `bson:"_id"`
	ID        string    `bson:"folder_id"`
	EnvID     string    `bson:"env_id"`
	ParentID  string    `bson:"parent_id"`
	Name      string    `bson:"name"`
	NameKey   string    `bson:"name_key"`
	CreatedAt time.Time `bson:"created_at"`
	Version   int       `bson:"version"`
}

func (d mongoFolderDoc) folder() Folder {
	return Folder{ID: d.ID, Env: tenancy.EnvID(d.EnvID), ParentID: d.ParentID, Name: d.Name, CreatedAt: d.CreatedAt, Version: d.Version}
}

func folderWriteErr(op, id string, err error) error {
	if mongo.IsDuplicateKeyError(err) {
		return ErrFolderExists
	}
	return fmt.Errorf("webapp: mongo folders: %s %s: %w", op, id, err)
}

func (s *MongoFolderStore) CreateFolder(ctx context.Context, f Folder) (Folder, error) {
	if err := s.ensure(); err != nil {
		return Folder{}, err
	}
	doc := mongoFolderDoc{Key: mongoFolderID(s.scope.Env, f.ID), ID: f.ID, EnvID: string(s.scope.Env), ParentID: f.ParentID, Name: f.Name,
		NameKey: NameKey(f.Name), CreatedAt: f.CreatedAt, Version: 1}
	if _, err := s.Collection.InsertOne(ctx, doc); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			// Collision de nom (index unique) — ou d'identifiant, qu'on
			// distingue pour ne pas mentir sur la raison.
			if n, cerr := s.Collection.CountDocuments(ctx, s.key(f.ID)); cerr == nil && n > 0 {
				return Folder{}, fmt.Errorf("webapp: mongo folders: identifiant %s déjà pris", f.ID)
			}
		}
		return Folder{}, folderWriteErr("create", f.ID, err)
	}
	return doc.folder(), nil
}

func (s *MongoFolderStore) GetFolder(ctx context.Context, id string) (Folder, bool, error) {
	if err := s.ensure(); err != nil {
		return Folder{}, false, err
	}
	var doc mongoFolderDoc
	err := s.Collection.FindOne(ctx, s.key(id)).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Folder{}, false, nil
	}
	if err != nil {
		return Folder{}, false, fmt.Errorf("webapp: mongo folders: get %s: %w", id, err)
	}
	return doc.folder(), true, nil
}

func (s *MongoFolderStore) ListFolders(ctx context.Context) ([]Folder, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	cur, err := s.Collection.Find(ctx, bson.M{"env_id": string(s.scope.Env)})
	if err != nil {
		return nil, fmt.Errorf("webapp: mongo folders: list: %w", err)
	}
	defer cur.Close(ctx)
	var out []Folder
	for cur.Next(ctx) {
		var doc mongoFolderDoc
		if err := cur.Decode(&doc); err != nil {
			return nil, fmt.Errorf("webapp: mongo folders: list: %w", err)
		}
		out = append(out, doc.folder())
	}
	return out, cur.Err()
}

func (s *MongoFolderStore) set(ctx context.Context, op, id string, fields bson.M) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Collection.UpdateOne(ctx, s.key(id), bson.M{"$inc": bson.M{"version": 1}, "$set": fields})
	if err != nil {
		return folderWriteErr(op, id, err)
	}
	if res.MatchedCount == 0 {
		return ErrFolderNotFound
	}
	return nil
}

func (s *MongoFolderStore) SetFolderName(ctx context.Context, id, name string) error {
	return s.set(ctx, "rename", id, bson.M{"name": name, "name_key": NameKey(name)})
}

func (s *MongoFolderStore) SetFolderParent(ctx context.Context, id, parentID string) error {
	return s.set(ctx, "move", id, bson.M{"parent_id": parentID})
}

func (s *MongoFolderStore) DeleteFolder(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Collection.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("webapp: mongo folders: delete %s: %w", id, err)
	}
	if res.DeletedCount == 0 {
		return ErrFolderNotFound
	}
	return nil
}
