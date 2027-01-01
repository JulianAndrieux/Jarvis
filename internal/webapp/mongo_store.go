package webapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// MongoStore implémente Store via MongoDB (Atlas en production).
//
// Portée de l'exception à "aucune donnée ne sort de la machine" (voir
// CLAUDE.md) : les documents uploadés via l'interface web (PDF sources
// compris) sont envoyés à Atlas — décision explicite de l'utilisateur,
// pas une fuite accidentelle. `jarvis` (la CLI locale) et
// `internal/store` (persistance JSON sur disque, `jarvis process
// --out-dir`) sont inchangés et n'envoient toujours rien nulle part.
type MongoStore struct {
	Collection *mongo.Collection
	// scope : l'environnement vu par cette instance. Renseigné par For ;
	// vide, toute opération est refusée (voir ensure). Chaque filtre passe
	// par key() ou y ajoute env_id — c'est ce qui rend un oubli de
	// cloisonnement structurellement difficile, et le contrat d'isolation
	// le vérifie méthode par méthode.
	scope tenancy.Scope
	// Files est le bucket GridFS des fichiers des jobs (original, version
	// PDF, aperçu) — jalon 25 : plus de limite de 16 Mo par document, et
	// Get ne transfère plus le fichier à chaque lecture (le volet d'un
	// document en cours le relisait toutes les 2 s). Nommé
	// "<collection>_files" pour que la collection de test ait le sien.
	Files *mongo.GridFSBucket
}

// NewMongoStore se connecte à uri et retourne un MongoStore prêt à
// l'emploi sur database.collection. Ping échoue tôt (à la construction)
// plutôt qu'au premier job soumis si la base est injoignable.
func NewMongoStore(ctx context.Context, uri, database, collection string) (*MongoStore, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, fmt.Errorf("webapp: connect to mongodb: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("webapp: ping mongodb: %w", err)
	}
	db := client.Database(database)
	s := &MongoStore{
		Collection: db.Collection(collection),
		Files:      db.GridFSBucket(options.GridFSBucket().SetName(collection + "_files")),
		// Scopé sur l'unique environnement tant que l'authentification
		// n'existe pas : choix du câblage, explicite ici, que le jalon 45
		// remplacera par la portée de la session.
		scope: tenancy.Scope{Env: tenancy.Local, Role: tenancy.RoleOwner},
	}
	s.ensureIndexes(ctx)
	return s, nil
}

// jobIndexes : les filtres fréquents de la collection, toujours précédés de
// l'environnement (le cloisonnement est dans chaque filtre). Ticket
// « Import en masse » : l'attente du calme et le traitement d'un dossier
// comptent par statut, la grille trie par date — sans index, autant de
// parcours complets d'une collection de milliers de documents lourds. Le
// doublon par SHA-256 et la grille d'un dossier ont les leurs
// (EnsureIndexes).
var jobIndexes = []bson.D{
	{{Key: "env_id", Value: 1}, {Key: "status", Value: 1}},
	{{Key: "env_id", Value: 1}, {Key: "created_at", Value: -1}},
	// Recherche des doublons par nom et taille (Duplicates, ticket « trier
	// les documents »).
	{{Key: "env_id", Value: 1}, {Key: "size", Value: 1}, {Key: "filename", Value: 1}},
}

// ensureIndexes crée les index (idempotent). Un échec est journalisé sans
// empêcher le démarrage : un index est une optimisation, et un index de
// mêmes clés déjà créé avec d'autres options ne doit pas rendre
// l'application inutilisable. Un index par appel, pour qu'un conflit
// n'empêche pas les autres.
func (s *MongoStore) ensureIndexes(ctx context.Context) {
	for _, keys := range jobIndexes {
		_, err := s.Collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
		var se mongo.ServerError
		if errors.As(err, &se) && se.HasErrorCode(85) {
			continue // IndexOptionsConflict : les mêmes clés sont déjà indexées, sous un autre nom
		}
		if err != nil {
			slog.ErrorContext(ctx, "webapp: index MongoDB non créé", "keys", fmt.Sprint(keys), "collection", s.Collection.Name(), "err", err)
		}
	}
}

// Database : la base des jobs, pour y ranger les collections voisines
// (dossiers) sans ouvrir une seconde connexion.
func (s *MongoStore) Database() *mongo.Database { return s.Collection.Database() }

func (s *MongoStore) For(scope tenancy.Scope) Store {
	c := *s
	c.scope = scope
	return &c
}

// key : le filtre d'un job précis. Un identifiant d'un autre
// environnement ne correspond à rien — donc 404, jamais 403 : un 403
// confirmerait son existence.
func (s *MongoStore) key(id string) bson.M {
	return bson.M{"_id": id, "env_id": string(s.scope.Env)}
}

// ensure refuse une opération sans environnement plutôt que d'écrire dans
// un environnement vide.
func (s *MongoStore) ensure() error {
	if err := s.scope.Valid(); err != nil {
		return fmt.Errorf("webapp: mongo: %w", err)
	}
	return nil
}

func (s *MongoStore) Create(ctx context.Context, job Job) (Job, error) {
	if err := s.ensure(); err != nil {
		return Job{}, err
	}
	doc, err := jobToDoc(s.scope.Env, job)
	if err != nil {
		return Job{}, fmt.Errorf("webapp: mongo create %s: %w", job.ID, err)
	}
	// L'identifiant est unique dans toute l'instance (clé _id, QUA-01). Ce
	// pré-contrôle est le seul filtre du store sans env_id, et c'est voulu :
	// l'unicité est globale. Il ne rend qu'une existence, jamais un contenu
	// d'un autre environnement. Il évite surtout que putFile ci-dessous
	// remplace l'original d'un job existant avant que l'insertion échoue.
	n, err := s.Collection.CountDocuments(ctx, bson.M{"_id": job.ID}, options.Count().SetLimit(1))
	if err != nil {
		return Job{}, fmt.Errorf("webapp: mongo create %s: %w", job.ID, err)
	}
	if n > 0 {
		return Job{}, fmt.Errorf("webapp: mongo create %s: %w", job.ID, ErrJobExists)
	}
	// Le fichier d'abord : un job n'existe jamais sans son original. Si
	// l'insertion échoue ensuite, le fichier orphelin est retiré.
	if job.Content != nil {
		if err := s.putFile(ctx, job.ID, FileOriginal, job.Content); err != nil {
			return Job{}, wrapQuota(fmt.Errorf("webapp: mongo create %s: %w", job.ID, err))
		}
	}
	if _, err := s.Collection.InsertOne(ctx, doc); err != nil {
		if job.Content != nil {
			_ = s.deleteFile(ctx, job.ID, FileOriginal)
		}
		// Deux Create simultanés du même identifiant : le pré-contrôle ne
		// ferme pas la fenêtre, la clé _id refuse le second. Limite assumée
		// (impossible en pratique avec randomID) : dans le même
		// environnement, l'original du premier a pu être réécrit.
		if mongo.IsDuplicateKeyError(err) {
			return Job{}, fmt.Errorf("webapp: mongo create %s: %w", job.ID, ErrJobExists)
		}
		return Job{}, wrapQuota(fmt.Errorf("webapp: mongo create %s: %w", job.ID, err))
	}
	return job, nil
}

// fileID : identifiant d'un fichier dans GridFS, préfixé par
// l'environnement — ainsi une lecture mal scopée ne peut pas tomber sur
// les octets d'un autre environnement, même si l'identifiant du job fuit.
// legacyFileID est la forme d'avant le cloisonnement, encore lue par
// ReadFile mais seulement après avoir vérifié que le job appartient bien à
// l'environnement courant (voir ReadFile) : pas besoin de déplacer des
// octets pour migrer.
func fileID(env tenancy.EnvID, id string, name FileName) string {
	return string(env) + "/" + id + "/" + string(name)
}

func legacyFileID(id string, name FileName) string { return id + "/" + string(name) }

// putFile remplace le fichier name du job id dans GridFS.
func (s *MongoStore) putFile(ctx context.Context, id string, name FileName, data []byte) error {
	if err := s.deleteFile(ctx, id, name); err != nil {
		return err
	}
	if err := s.Files.UploadFromStreamWithID(ctx, fileID(s.scope.Env, id, name), string(name), bytes.NewReader(data)); err != nil {
		return fmt.Errorf("upload %s: %w", name, err)
	}
	return nil
}

func (s *MongoStore) deleteFile(ctx context.Context, id string, name FileName) error {
	err := s.Files.Delete(ctx, fileID(s.scope.Env, id, name))
	if err != nil && !errors.Is(err, mongo.ErrFileNotFound) {
		return fmt.Errorf("delete %s: %w", name, err)
	}
	return nil
}

func (s *MongoStore) WriteFile(ctx context.Context, id string, name FileName, data []byte) error {
	if err := s.ensure(); err != nil {
		return err
	}
	n, err := s.Collection.CountDocuments(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("webapp: mongo write %s/%s: %w", id, name, err)
	}
	if n == 0 {
		return fmt.Errorf("webapp: mongo write %s/%s: job not found", id, name)
	}
	if err := s.putFile(ctx, id, name, data); err != nil {
		return wrapQuota(fmt.Errorf("webapp: mongo write %s/%s: %w", id, name, err))
	}
	return nil
}

func (s *MongoStore) ReadFile(ctx context.Context, id string, name FileName) ([]byte, bool, error) {
	if err := s.ensure(); err != nil {
		return nil, false, err
	}
	var buf bytes.Buffer
	_, err := s.Files.DownloadToStream(ctx, fileID(s.scope.Env, id, name), &buf)
	if err == nil {
		return buf.Bytes(), true, nil
	}
	if !errors.Is(err, mongo.ErrFileNotFound) {
		return nil, false, fmt.Errorf("webapp: mongo read %s/%s: %w", id, name, err)
	}
	// Fichier écrit avant le cloisonnement (identifiant sans
	// environnement). On ne le lit qu'après avoir vérifié que le job
	// appartient à cet environnement : sans cette vérification, un
	// identifiant d'un autre environnement suffirait à récupérer ses
	// octets.
	n, cerr := s.Collection.CountDocuments(ctx, s.key(id))
	if cerr != nil {
		return nil, false, fmt.Errorf("webapp: mongo read %s/%s: %w", id, name, cerr)
	}
	if n == 0 {
		return nil, false, nil
	}
	buf.Reset()
	if _, err := s.Files.DownloadToStream(ctx, legacyFileID(id, name), &buf); err == nil {
		return buf.Bytes(), true, nil
	} else if !errors.Is(err, mongo.ErrFileNotFound) {
		return nil, false, fmt.Errorf("webapp: mongo read legacy %s/%s: %w", id, name, err)
	}
	if name != FileOriginal {
		return nil, false, nil
	}
	// Job créé avant le jalon 25 : le PDF est dans le champ "content" du
	// document. Lu tel quel, sans migration.
	var legacy struct {
		Content []byte `bson:"content"`
	}
	err = s.Collection.FindOne(ctx, s.key(id), options.FindOne().SetProjection(bson.M{"content": 1})).Decode(&legacy)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("webapp: mongo read legacy content %s: %w", id, err)
	}
	if len(legacy.Content) == 0 {
		return nil, false, nil
	}
	return legacy.Content, true, nil
}

func (s *MongoStore) Get(ctx context.Context, id string) (Job, bool, error) {
	if err := s.ensure(); err != nil {
		return Job{}, false, err
	}
	var doc mongoJobDoc
	err := s.Collection.FindOne(ctx, s.key(id), options.FindOne().SetProjection(bson.M{"content": 0})).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("webapp: mongo get %s: %w", id, err)
	}
	job, err := docToJob(doc)
	if err != nil {
		return Job{}, false, fmt.Errorf("webapp: mongo get %s: %w", id, err)
	}
	return job, true, nil
}

// Update ne réécrit que les champs qui changent réellement après création
// (statut, type de document, résultat, erreur, FinishedAt) via
// $set — pas Content : pas de raison de retransmettre le PDF source
// (potentiellement volumineux) à chaque transition de statut.
//
// doc_type fait partie de ce $set depuis la classification automatique
// (jalon 15) : il n'est plus connu à Create (job.DocType == "" à la
// soumission), seulement une fois le job terminé — l'oublier ici laissait
// le champ vide en base pour toujours, alors que le job.templ affichait
// bien le bon type juste après le traitement (lu depuis result_json, pas
// depuis doc_type) : un rechargement de /jobs/{id} perdait silencieusement
// l'information. Trouvé en testant un vrai upload bout en bout, pas en
// relecture.
func (s *MongoStore) Update(ctx context.Context, job Job) error {
	if err := s.ensure(); err != nil {
		return err
	}
	var resultJSON []byte
	if job.Result != nil {
		b, err := json.Marshal(job.Result)
		if err != nil {
			return fmt.Errorf("webapp: mongo update %s: marshal result: %w", job.ID, err)
		}
		resultJSON = b
	}

	update := bson.M{"$inc": bson.M{"version": 1}, "$set": bson.M{
		"status":      string(job.Status),
		"doc_type":    job.DocType,
		"started_at":  job.StartedAt,
		"finished_at": job.FinishedAt,
		"result_json": resultJSON,
		"err":         job.Err,
		"search_text": job.SearchText,
		"index_only":  job.IndexOnly,
		"ocr_pages":   job.OCRPages,
	}}

	res, err := s.Collection.UpdateOne(ctx, s.key(job.ID), update)
	if err != nil {
		return wrapQuota(fmt.Errorf("webapp: mongo update %s: %w", job.ID, err))
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("webapp: mongo update %s: job not found", job.ID)
	}
	return nil
}

// Delete supprime définitivement le job id (bibliothèque de documents,
// jalon 18).
func (s *MongoStore) SetThumbnail(ctx context.Context, id string, png []byte) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Collection.UpdateOne(ctx, s.key(id), bson.M{"$inc": bson.M{"version": 1}, "$set": bson.M{"thumbnail": png}})
	if err != nil {
		return wrapQuota(fmt.Errorf("webapp: mongo set thumbnail %s: %w", id, err))
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("webapp: mongo set thumbnail %s: job not found", id)
	}
	return nil
}

// SetTags et SetComment : $set du seul champ concerné (cf. Store).
func (s *MongoStore) SetTags(ctx context.Context, id string, tags []string) error {
	return s.setField(ctx, id, "tags", tags)
}

func (s *MongoStore) SetComment(ctx context.Context, id, comment string) error {
	return s.setField(ctx, id, "comment", comment)
}

// SetFolder : $set du seul champ folder_id (cf. Store).
func (s *MongoStore) SetFolder(ctx context.Context, id, folderID string) error {
	return s.setField(ctx, id, "folder_id", folderID)
}

// summaryProjection : les champs lourds jamais chargés par une liste ou un
// contrôle de doublon.
var summaryProjection = bson.M{"content": 0, "result_json": 0, "thumbnail": 0, "progress_json": 0}

// FindByHash : le plus ancien job de l'environnement ayant ce hash.
func (s *MongoStore) FindByHash(ctx context.Context, hash string) (Job, bool, error) {
	if err := s.ensure(); err != nil {
		return Job{}, false, err
	}
	if hash == "" {
		return Job{}, false, nil
	}
	var doc mongoJobDoc
	err := s.Collection.FindOne(ctx, bson.M{"env_id": string(s.scope.Env), "source_hash": hash},
		options.FindOne().SetProjection(summaryProjection).SetSort(bson.D{{Key: "created_at", Value: 1}})).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("webapp: mongo find by hash: %w", err)
	}
	job, err := docToJob(doc)
	if err != nil {
		return Job{}, false, fmt.Errorf("webapp: mongo find by hash: %w", err)
	}
	return job, true, nil
}

// CountByFolder : une agrégation côté serveur ; un document sans champ
// folder_id (antérieur aux dossiers) compte pour la racine.
func (s *MongoStore) CountByFolder(ctx context.Context) (map[string]int, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	cur, err := s.Collection.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"env_id": string(s.scope.Env)}}},
		{{Key: "$group", Value: bson.M{"_id": bson.M{"$ifNull": bson.A{"$folder_id", ""}}, "n": bson.M{"$sum": 1}}}},
	})
	if err != nil {
		return nil, fmt.Errorf("webapp: mongo count by folder: %w", err)
	}
	defer cur.Close(ctx)
	out := map[string]int{}
	for cur.Next(ctx) {
		var row struct {
			ID string `bson:"_id"`
			N  int    `bson:"n"`
		}
		if err := cur.Decode(&row); err != nil {
			return nil, fmt.Errorf("webapp: mongo count by folder: %w", err)
		}
		out[row.ID] += row.N
	}
	return out, cur.Err()
}

// Duplicates : deux agrégations côté serveur (par hash ; par nom en
// minuscules et taille), puis la relecture des membres en résumé et la
// fusion commune à la fake. Un groupe par nom+taille dont tous les membres
// ont le même hash est écarté dès le serveur (le groupe par hash le dit
// déjà). $toLower ne normalise pas les accents comme normalizeName : les
// groupes sont refaits en Go — un doublon au nom accentué différemment
// peut être manqué, jamais inventé.
func (s *MongoStore) Duplicates(ctx context.Context, limit int) ([]DuplicateGroup, bool, error) {
	if err := s.ensure(); err != nil {
		return nil, false, err
	}
	limit = duplicateLimit(limit)
	env := string(s.scope.Env)
	opts := options.Aggregate().SetAllowDiskUse(true)
	collect := func(pipeline mongo.Pipeline) ([][]string, error) {
		cur, err := s.Collection.Aggregate(ctx, pipeline, opts)
		if err != nil {
			return nil, err
		}
		defer cur.Close(ctx)
		var out [][]string
		for cur.Next(ctx) {
			var row struct {
				IDs []string `bson:"ids"`
			}
			if err := cur.Decode(&row); err != nil {
				return nil, err
			}
			out = append(out, row.IDs)
		}
		return out, cur.Err()
	}
	hashRows, err := collect(mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"env_id": env, "source_hash": bson.M{"$exists": true, "$ne": ""}}}},
		{{Key: "$sort", Value: bson.D{{Key: "created_at", Value: 1}}}},
		{{Key: "$group", Value: bson.M{"_id": "$source_hash", "ids": bson.M{"$push": "$_id"}, "n": bson.M{"$sum": 1}, "first": bson.M{"$min": "$created_at"}}}},
		{{Key: "$match", Value: bson.M{"n": bson.M{"$gt": 1}}}},
		{{Key: "$sort", Value: bson.D{{Key: "first", Value: 1}, {Key: "_id", Value: 1}}}},
		{{Key: "$limit", Value: limit + 1}},
	})
	if err != nil {
		return nil, false, fmt.Errorf("webapp: mongo duplicates (hash): %w", err)
	}
	nameRows, err := collect(mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"env_id": env, "size": bson.M{"$gt": 0}}}},
		{{Key: "$sort", Value: bson.D{{Key: "created_at", Value: 1}}}},
		{{Key: "$group", Value: bson.M{
			"_id":    bson.M{"f": bson.M{"$toLower": "$filename"}, "s": "$size"},
			"ids":    bson.M{"$push": "$_id"},
			"n":      bson.M{"$sum": 1},
			"hashes": bson.M{"$addToSet": bson.M{"$ifNull": bson.A{"$source_hash", ""}}},
			"first":  bson.M{"$min": "$created_at"},
		}}},
		// Seuls comptent les groupes où une empreinte manque : deux
		// empreintes connues tranchent seules (SameContent).
		{{Key: "$match", Value: bson.M{"n": bson.M{"$gt": 1}, "$expr": bson.M{"$in": bson.A{"", "$hashes"}}}}},
		{{Key: "$sort", Value: bson.D{{Key: "first", Value: 1}}}},
		{{Key: "$limit", Value: limit + 1}},
	})
	if err != nil {
		return nil, false, fmt.Errorf("webapp: mongo duplicates (nom): %w", err)
	}
	var ids []string
	for _, rows := range [][][]string{hashRows, nameRows} {
		for _, r := range rows {
			ids = append(ids, r...)
		}
	}
	byID := map[string]Job{}
	if len(ids) > 0 {
		proj := bson.M{"content": 0, "result_json": 0, "thumbnail": 0, "progress_json": 0, "search_text": 0}
		cur, err := s.Collection.Find(ctx, bson.M{"_id": bson.M{"$in": ids}, "env_id": env}, options.Find().SetProjection(proj))
		if err != nil {
			return nil, false, fmt.Errorf("webapp: mongo duplicates: %w", err)
		}
		defer cur.Close(ctx)
		for cur.Next(ctx) {
			var doc mongoJobDoc
			if err := cur.Decode(&doc); err != nil {
				return nil, false, fmt.Errorf("webapp: mongo duplicates: decode: %w", err)
			}
			job, err := docToJob(doc)
			if err != nil {
				return nil, false, fmt.Errorf("webapp: mongo duplicates: %w", err)
			}
			byID[job.ID] = job
		}
		if err := cur.Err(); err != nil {
			return nil, false, fmt.Errorf("webapp: mongo duplicates: %w", err)
		}
	}
	members := func(r []string) []Job {
		var out []Job
		for _, id := range r {
			if j, ok := byID[id]; ok {
				out = append(out, j)
			}
		}
		return out
	}
	var hash, name []DuplicateGroup
	for _, r := range hashRows {
		js := members(r)
		if len(js) > 0 {
			hash = append(hash, DuplicateGroup{Reason: ReasonHash, Key: js[0].SourceHash, Jobs: js})
		}
	}
	for _, r := range nameRows {
		name = append(name, groupJobs(members(r), ReasonNameSize, nameSizeKey)...)
	}
	groups, more := mergeDuplicateGroups(hash, name, limit)
	return groups, more || len(hashRows) > limit || len(nameRows) > limit, nil
}

// EnsureIndexes : le contrôle de doublon (env_id, source_hash) et la grille
// d'un dossier (env_id, folder_id, created_at). Idempotent. Pas d'index
// unique sur le hash : des doublons déjà en base le feraient échouer.
func (s *MongoStore) EnsureIndexes(ctx context.Context) error {
	_, err := s.Collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "source_hash", Value: 1}}, Options: options.Index().SetName("env_source_hash")},
		{Keys: bson.D{{Key: "env_id", Value: 1}, {Key: "folder_id", Value: 1}, {Key: "created_at", Value: -1}}, Options: options.Index().SetName("env_folder_created")},
	})
	if err != nil {
		return fmt.Errorf("webapp: mongo indexes: %w", err)
	}
	return nil
}

func (s *MongoStore) setField(ctx context.Context, id, field string, value any) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Collection.UpdateOne(ctx, s.key(id), bson.M{"$inc": bson.M{"version": 1}, "$set": bson.M{field: value}})
	if err != nil {
		return fmt.Errorf("webapp: mongo set %s %s: %w", field, id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("webapp: mongo set %s %s: job not found", field, id)
	}
	return nil
}

func (s *MongoStore) SetProgress(ctx context.Context, id string, progress *pipeline.Progress) error {
	if err := s.ensure(); err != nil {
		return err
	}
	update := bson.M{"$inc": bson.M{"version": 1}, "$unset": bson.M{"progress_json": ""}}
	if progress != nil {
		b, err := json.Marshal(progress)
		if err != nil {
			return fmt.Errorf("webapp: mongo set progress %s: marshal: %w", id, err)
		}
		update = bson.M{"$inc": bson.M{"version": 1}, "$set": bson.M{"progress_json": b}}
	}
	res, err := s.Collection.UpdateOne(ctx, s.key(id), update)
	if err != nil {
		return fmt.Errorf("webapp: mongo set progress %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("webapp: mongo set progress %s: job not found", id)
	}
	return nil
}

func (s *MongoStore) Delete(ctx context.Context, id string) error {
	if err := s.ensure(); err != nil {
		return err
	}
	res, err := s.Collection.DeleteOne(ctx, s.key(id))
	if err != nil {
		return fmt.Errorf("webapp: mongo delete %s: %w", id, err)
	}
	if res.DeletedCount == 0 {
		return fmt.Errorf("webapp: mongo delete %s: job not found", id)
	}
	for _, name := range []FileName{FileOriginal, FileRendition, FilePreview} {
		if err := s.deleteFile(ctx, id, name); err != nil {
			return fmt.Errorf("webapp: mongo delete %s: %w", id, err)
		}
	}
	return nil
}

// MigrateComments donne un commentaire vide à chaque document qui n'en a
// pas encore (documents antérieurs au ticket "Ajouter commentaire sur
// document") et retourne le nombre de documents modifiés. Idempotente :
// lancée à chaque démarrage, elle ne touche jamais un commentaire écrit.
func (s *MongoStore) MigrateComments(ctx context.Context) (int64, error) {
	if err := s.ensure(); err != nil {
		return 0, err
	}
	res, err := s.Collection.UpdateMany(ctx,
		bson.M{"comment": bson.M{"$exists": false}, "env_id": string(s.scope.Env)},
		bson.M{"$set": bson.M{"comment": ""}})
	if err != nil {
		return 0, fmt.Errorf("webapp: mongo migrate comments: %w", err)
	}
	return res.ModifiedCount, nil
}

// List retourne les jobs correspondant à q (bibliothèque de documents,
// jalon 17), triés du plus récent au plus ancien. q.Search filtre sur
// filename/doc_type/tags/comment/search_text (le texte du document — jalon 18,
// "chercher dans les documents") via une regex insensible à la casse —
// pas d'index de recherche plein texte dédié : la collection est petite,
// $regex suffit et reste remplaçable en un jour si le volume grandit.
func (s *MongoStore) List(ctx context.Context, q ListQuery) ([]Job, error) {
	if err := s.ensure(); err != nil {
		return nil, err
	}
	limit := int64(q.Limit)
	if limit == 0 {
		limit = int64(DefaultListLimit)
	}
	filter := s.jobFilter(q)
	// Le contenu inline des jobs d'avant le jalon 25 n'est jamais rechargé
	// par une liste.
	opts := options.Find().SetSort(bson.D{{Key: "created_at", Value: -1}}).SetLimit(limit).SetProjection(bson.M{"content": 0})
	if q.SummaryOnly {
		opts.SetProjection(bson.M{"content": 0, "result_json": 0, "thumbnail": 0, "progress_json": 0})
	}
	cur, err := s.Collection.Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("webapp: mongo list: %w", err)
	}
	defer cur.Close(ctx)

	var jobs []Job
	for cur.Next(ctx) {
		var doc mongoJobDoc
		if err := cur.Decode(&doc); err != nil {
			return nil, fmt.Errorf("webapp: mongo list: decode: %w", err)
		}
		job, err := docToJob(doc)
		if err != nil {
			return nil, fmt.Errorf("webapp: mongo list: %w", err)
		}
		jobs = append(jobs, job)
	}
	if err := cur.Err(); err != nil {
		return nil, fmt.Errorf("webapp: mongo list: %w", err)
	}
	return jobs, nil
}

// jobFilter : le filtre BSON d'une ListQuery, partagé par List et Count —
// une seule copie, pour qu'un compte ne puisse pas porter sur d'autres
// documents que la liste correspondante.
func (s *MongoStore) jobFilter(q ListQuery) bson.M {
	// Le cloisonnement d'abord : aucune liste, aucun compte ne traverse un
	// environnement.
	and := bson.A{bson.M{"env_id": string(s.scope.Env)}}
	if q.Search != "" {
		re := bson.M{"$regex": q.Search, "$options": "i"}
		and = append(and, bson.M{"$or": bson.A{
			bson.M{"filename": re},
			bson.M{"doc_type": re},
			bson.M{"tags": re},
			bson.M{"comment": re},
			bson.M{"search_text": re},
		}})
	}
	if q.Status != "" {
		and = append(and, bson.M{"status": string(q.Status)})
	}
	if q.ExcludeIndexOnly {
		// Champ absent (omitempty) ou faux : pas une indexation.
		and = append(and, bson.M{"index_only": bson.M{"$ne": true}})
	}
	if q.FolderFilter {
		or := bson.A{bson.M{"folder_id": bson.M{"$in": append([]string{}, q.Folders...)}}}
		if slices.Contains(q.Folders, "") {
			// La racine : aussi les documents d'avant les dossiers, sans
			// champ folder_id (aucune migration).
			or = append(or, bson.M{"folder_id": bson.M{"$exists": false}})
		}
		and = append(and, bson.M{"$or": or})
	}
	if !q.CreatedFrom.IsZero() {
		and = append(and, bson.M{"created_at": bson.M{"$gte": q.CreatedFrom}})
	}
	if !q.CreatedBefore.IsZero() {
		and = append(and, bson.M{"created_at": bson.M{"$lt": q.CreatedBefore}})
	}
	switch q.Format {
	case "":
	case "pdf":
		// Un job antérieur au jalon 25 n'a pas de format : c'était un PDF.
		and = append(and, bson.M{"$or": bson.A{
			bson.M{"format": "pdf"},
			bson.M{"format": bson.M{"$exists": false}},
			bson.M{"format": ""},
		}})
	default:
		and = append(and, bson.M{"format": q.Format})
	}
	return bson.M{"$and": and}
}

// Count compte côté serveur (CountDocuments) : le tableau de bord veut
// des totaux, jamais les jobs eux-mêmes.
func (s *MongoStore) Count(ctx context.Context, q ListQuery) (int, error) {
	n, err := s.Collection.CountDocuments(ctx, s.jobFilter(q))
	if err != nil {
		return 0, fmt.Errorf("webapp: mongo count: %w", err)
	}
	return int(n), nil
}

// mongoJobDoc est la représentation BSON d'un Job. Result est stocké tel
// quel en JSON (ResultJSON) plutôt qu'en BSON imbriqué : pipeline.Result
// et ses sous-structs (triage.Result, extraction.Result...) portent des
// json.RawMessage, que le driver BSON ne sait pas transformer
// automatiquement en document imbriqué lisible — le JSON est de toute
// façon déjà le format canonique du projet (mêmes octets que
// internal/store écrit sur disque).
type mongoJobDoc struct {
	ID string `bson:"_id"`
	// EnvID : l'environnement propriétaire. Sans omitempty — un document
	// sans ce champ est un enregistrement d'avant le cloisonnement, qu'on
	// veut pouvoir compter (CountUnstamped) plutôt que confondre avec un
	// environnement nommé "".
	EnvID      string    `bson:"env_id"`
	DocType    string    `bson:"doc_type"`
	Filename   string    `bson:"filename"`
	Content    []byte    `bson:"content"`
	Status     string    `bson:"status"`
	CreatedAt  time.Time `bson:"created_at"`
	StartedAt  time.Time `bson:"started_at,omitempty"`
	FinishedAt time.Time `bson:"finished_at,omitempty"`
	ResultJSON []byte    `bson:"result_json,omitempty"`
	Err        string    `bson:"err,omitempty"`
	Tags       []string  `bson:"tags,omitempty"`
	// Comment sans omitempty : un commentaire vide reste un champ présent
	// (critère d'acceptation, cf. MigrateComments).
	Comment string `bson:"comment"`
	// FolderID : absent pour un document à la racine (et pour tous ceux
	// d'avant les dossiers) — cf. jobFilter.
	FolderID   string `bson:"folder_id,omitempty"`
	SearchText string `bson:"search_text,omitempty"`
	Thumbnail  []byte `bson:"thumbnail,omitempty"`
	// ProgressJSON : pipeline.Progress sérialisé (jalon 23), même
	// principe que ResultJSON.
	ProgressJSON []byte `bson:"progress_json,omitempty"`

	// Version : voir Job.Version.
	Version    int    `bson:"version,omitempty"`
	Format     string `bson:"format,omitempty"`
	MIME       string `bson:"mime,omitempty"`
	Size       int64  `bson:"size,omitempty"`
	SourceHash string `bson:"source_hash,omitempty"`
	// Import en masse : mode indexation seule, pages à lire par OCR (cf.
	// Job).
	IndexOnly bool `bson:"index_only,omitempty"`
	OCRPages  int  `bson:"ocr_pages,omitempty"`
	// Generated : fichier créé par l'assistant (cf. Job) ; jamais dans le
	// $set d'Update.
	Generated bool `bson:"generated,omitempty"`
}

func jobToDoc(env tenancy.EnvID, job Job) (mongoJobDoc, error) {
	doc := mongoJobDoc{
		ID: job.ID, EnvID: string(env), DocType: job.DocType, Filename: job.Filename,
		Status:    string(job.Status),
		CreatedAt: job.CreatedAt, StartedAt: job.StartedAt, FinishedAt: job.FinishedAt, Err: job.Err,
		Tags: job.Tags, Comment: job.Comment, FolderID: job.FolderID, SearchText: job.SearchText, Thumbnail: job.Thumbnail,
		Format: job.Format, MIME: job.MIME, Size: job.Size, SourceHash: job.SourceHash,
		IndexOnly: job.IndexOnly, OCRPages: job.OCRPages, Generated: job.Generated,
		Version: 1,
	}
	if job.Result != nil {
		b, err := json.Marshal(job.Result)
		if err != nil {
			return mongoJobDoc{}, fmt.Errorf("marshal result: %w", err)
		}
		doc.ResultJSON = b
	}
	if job.Progress != nil {
		b, err := json.Marshal(job.Progress)
		if err != nil {
			return mongoJobDoc{}, fmt.Errorf("marshal progress: %w", err)
		}
		doc.ProgressJSON = b
	}
	return doc, nil
}

func docToJob(doc mongoJobDoc) (Job, error) {
	job := Job{
		ID: doc.ID, Env: tenancy.EnvID(doc.EnvID), DocType: doc.DocType, Filename: doc.Filename,
		Status:    Status(doc.Status),
		CreatedAt: doc.CreatedAt, StartedAt: doc.StartedAt, FinishedAt: doc.FinishedAt, Err: doc.Err,
		Tags: doc.Tags, Comment: doc.Comment, FolderID: doc.FolderID, SearchText: doc.SearchText, Thumbnail: doc.Thumbnail,
		Format: doc.Format, MIME: doc.MIME, Size: doc.Size, SourceHash: doc.SourceHash,
		IndexOnly: doc.IndexOnly, OCRPages: doc.OCRPages, Generated: doc.Generated,
		Version: doc.Version,
	}
	if len(doc.ResultJSON) > 0 {
		var result pipeline.Result
		if err := json.Unmarshal(doc.ResultJSON, &result); err != nil {
			return Job{}, fmt.Errorf("unmarshal result: %w", err)
		}
		job.Result = &result
	}
	if len(doc.ProgressJSON) > 0 {
		var progress pipeline.Progress
		if err := json.Unmarshal(doc.ProgressJSON, &progress); err != nil {
			return Job{}, fmt.Errorf("unmarshal progress: %w", err)
		}
		job.Progress = &progress
	}
	return job, nil
}

// MigrateToEnv attribue l'environnement env à tout job qui n'en a pas
// encore — les documents d'avant le cloisonnement — et retourne le nombre
// de documents estampillés.
//
// Idempotente, donc sans risque à chaque démarrage (même principe que
// MigrateComments) : elle ne touche jamais un document déjà estampillé,
// donc jamais un document d'un autre environnement. Elle n'est correcte
// que tant qu'il n'existe qu'un seul environnement — ce qui est
// exactement la situation d'une installation qui vient de passer au
// cloisonnement. Après cette transition, elle ne trouve plus rien.
//
// Les fichiers GridFS ne sont pas déplacés : leur ancien identifiant est
// encore lu par ReadFile, mais seulement après vérification que le job
// appartient à l'environnement demandé (voir ReadFile).
func (s *MongoStore) MigrateToEnv(ctx context.Context, env tenancy.EnvID) (int64, error) {
	if env == "" {
		return 0, fmt.Errorf("webapp: migrate: %w", tenancy.ErrNoEnv)
	}
	res, err := s.Collection.UpdateMany(ctx,
		bson.M{"env_id": bson.M{"$exists": false}},
		bson.M{"$set": bson.M{"env_id": string(env)}})
	if err != nil {
		return 0, fmt.Errorf("webapp: migrate to env %s: %w", env, err)
	}
	return res.ModifiedCount, nil
}

// atlasQuotaCode : code d'erreur d'Atlas (AtlasError) quand l'espace de
// stockage de la base est plein — « you are over your space quota ».
const atlasQuotaCode = 8000

// isAtlasQuotaError reconnaît l'erreur d'Atlas « espace plein » : code
// 8000 avec « space quota » dans le message ; à défaut d'erreur serveur
// reconnaissable (enveloppée par GridFS, par exemple), le texte seul.
// Non vérifiable ici sans remplir une vraie base : si Atlas change de
// formulation, l'import retombe sur une erreur par fichier, sans perte.
func isAtlasQuotaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	var se mongo.ServerError
	if errors.As(err, &se) && se.HasErrorCode(atlasQuotaCode) {
		return strings.Contains(msg, "space quota")
	}
	return strings.Contains(msg, "over your space quota")
}

// wrapQuota rend une erreur de quota sous ErrStorageFull (message d'origine
// gardé), toute autre erreur telle quelle.
func wrapQuota(err error) error {
	if !isAtlasQuotaError(err) {
		return err
	}
	return fmt.Errorf("%w : %v", ErrStorageFull, err)
}

// CountUnstamped compte les jobs sans environnement. Sert à le dire au
// démarrage plutôt qu'à laisser un document devenir invisible en silence :
// toutes les requêtes filtrant sur env_id, un enregistrement non
// estampillé ne remonterait dans aucune liste.
func (s *MongoStore) CountUnstamped(ctx context.Context) (int64, error) {
	n, err := s.Collection.CountDocuments(ctx, bson.M{"env_id": bson.M{"$exists": false}})
	if err != nil {
		return 0, fmt.Errorf("webapp: count unstamped: %w", err)
	}
	return n, nil
}
