package dbsync

import (
	"context"
	"errors"
	"fmt"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// MirrorReport : ce qu'une convergence complète a fait.
type MirrorReport struct {
	Collections int
	Upserted    int64
	Deleted     int64
	Indexes     int
}

// DefaultMirrorBatch : documents écrits par lot.
const DefaultMirrorBatch = 500

// Mirror met dst en accord avec src, collection par collection (filtre :
// celles à garder ; nil = Replicated) : chaque document de src remplace
// celui de dst, les documents absents de src disparaissent de dst, les
// index de src sont posés sur dst. Aucune collection n'est jamais
// supprimée en entier. Idempotent : une convergence interrompue se relance
// sans dommage. Logf (facultatif) dit l'avancement par collection.
func Mirror(ctx context.Context, src, dst *mongo.Database, filter func(string) bool, batch int, logf func(string, ...any)) (MirrorReport, error) {
	var rep MirrorReport
	if filter == nil {
		filter = Replicated
	}
	if batch <= 0 {
		batch = DefaultMirrorBatch
	}
	names, err := src.ListCollectionNames(ctx, bson.D{{Key: "type", Value: "collection"}})
	if err != nil {
		return rep, fmt.Errorf("dbsync: collections de %s : %w", src.Name(), err)
	}
	for _, name := range names {
		if !filter(name) {
			continue
		}
		up, del, idx, err := mirrorCollection(ctx, src.Collection(name), dst.Collection(name), batch)
		rep.Upserted += up
		rep.Deleted += del
		rep.Indexes += idx
		if err != nil {
			return rep, fmt.Errorf("dbsync: %s : %w", name, err)
		}
		rep.Collections++
		if logf != nil {
			logf("dbsync: %s : %d document(s) copiés, %d supprimé(s)", name, up, del)
		}
	}
	return rep, nil
}

func mirrorCollection(ctx context.Context, src, dst *mongo.Collection, batch int) (upserted, deleted int64, indexes int, err error) {
	seen := map[string]struct{}{}
	cur, err := src.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return 0, 0, 0, err
	}
	var models []mongo.WriteModel
	flush := func() error {
		if len(models) == 0 {
			return nil
		}
		_, err := dst.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(false))
		if err != nil {
			return err
		}
		upserted += int64(len(models))
		models = models[:0]
		return nil
	}
	for cur.Next(ctx) {
		doc := append(bson.Raw(nil), cur.Current...)
		id := doc.Lookup("_id")
		seen[rawKey(id)] = struct{}{}
		models = append(models, mongo.NewReplaceOneModel().SetFilter(bson.D{{Key: "_id", Value: id}}).SetReplacement(doc).SetUpsert(true))
		if len(models) >= batch {
			if err := flush(); err != nil {
				cur.Close(ctx)
				return upserted, deleted, indexes, err
			}
		}
	}
	if err := cur.Err(); err != nil {
		cur.Close(ctx)
		return upserted, deleted, indexes, err
	}
	cur.Close(ctx)
	if err := flush(); err != nil {
		return upserted, deleted, indexes, err
	}

	// Ce que dst a en trop.
	dcur, err := dst.Find(ctx, bson.D{}, options.Find().SetProjection(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return upserted, deleted, indexes, err
	}
	var extra []bson.RawValue
	for dcur.Next(ctx) {
		id := dcur.Current.Lookup("_id")
		if _, ok := seen[rawKey(id)]; !ok {
			extra = append(extra, bson.RawValue{Type: id.Type, Value: append([]byte(nil), id.Value...)})
		}
	}
	err = dcur.Err()
	dcur.Close(ctx)
	if err != nil {
		return upserted, deleted, indexes, err
	}
	for i := 0; i < len(extra); i += batch {
		end := min(i+batch, len(extra))
		ids := bson.A{}
		for _, id := range extra[i:end] {
			ids = append(ids, id)
		}
		res, err := dst.DeleteMany(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}})
		if err != nil {
			return upserted, deleted, indexes, err
		}
		deleted += res.DeletedCount
	}

	indexes, err = copyIndexes(ctx, src, dst)
	return upserted, deleted, indexes, err
}

// Fill copie de src vers dst les documents des collections names que dst
// n'a pas, sans rien remplacer ni supprimer : pour les collections gardées
// en local seulement, dont la copie de src est ancienne et incomplète.
func Fill(ctx context.Context, src, dst *mongo.Database, names []string, batch int) (inserted int64, err error) {
	if batch <= 0 {
		batch = DefaultMirrorBatch
	}
	for _, name := range names {
		n, err := fillCollection(ctx, src.Collection(name), dst.Collection(name), batch)
		inserted += n
		if err != nil {
			return inserted, fmt.Errorf("dbsync: %s : %w", name, err)
		}
	}
	return inserted, nil
}

func fillCollection(ctx context.Context, src, dst *mongo.Collection, batch int) (inserted int64, err error) {
	cur, err := src.Find(ctx, bson.D{})
	if err != nil {
		return 0, err
	}
	defer cur.Close(ctx)
	var docs []any
	flush := func() error {
		if len(docs) == 0 {
			return nil
		}
		res, err := dst.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
		if res != nil {
			inserted += int64(len(res.InsertedIDs))
		}
		docs = docs[:0]
		if err != nil && !onlyDuplicates(err) {
			return err
		}
		return nil
	}
	for cur.Next(ctx) {
		docs = append(docs, append(bson.Raw(nil), cur.Current...))
		if len(docs) >= batch {
			if err := flush(); err != nil {
				return inserted, err
			}
		}
	}
	if err := cur.Err(); err != nil {
		return inserted, err
	}
	if err := flush(); err != nil {
		return inserted, err
	}
	_, err = copyIndexes(ctx, src, dst)
	return inserted, err
}

// onlyDuplicates : l'écriture n'a échoué que sur des documents déjà là.
func onlyDuplicates(err error) bool {
	var bulk mongo.BulkWriteException
	if !errors.As(err, &bulk) || bulk.WriteConcernError != nil || len(bulk.WriteErrors) == 0 {
		return false
	}
	for _, e := range bulk.WriteErrors {
		if e.Code != 11000 {
			return false
		}
	}
	return true
}

// copyIndexes pose sur dst les index de src (sauf _id_). Un index déjà
// présent n'est pas une erreur.
func copyIndexes(ctx context.Context, src, dst *mongo.Collection) (int, error) {
	cur, err := src.Indexes().List(ctx)
	if err != nil {
		return 0, err
	}
	defer cur.Close(ctx)
	n := 0
	for cur.Next(ctx) {
		spec := cur.Current
		name, _ := spec.Lookup("name").StringValueOK()
		if name == "_id_" {
			continue
		}
		keys, ok := spec.Lookup("key").DocumentOK()
		if !ok {
			continue
		}
		opts := options.Index().SetName(name)
		if v, ok := spec.Lookup("unique").BooleanOK(); ok {
			opts.SetUnique(v)
		}
		if v, ok := spec.Lookup("sparse").BooleanOK(); ok {
			opts.SetSparse(v)
		}
		if v, ok := spec.Lookup("partialFilterExpression").DocumentOK(); ok {
			opts.SetPartialFilterExpression(v)
		}
		if v, err := spec.LookupErr("expireAfterSeconds"); err == nil {
			if secs, ok := v.AsInt64OK(); ok {
				opts.SetExpireAfterSeconds(int32(secs))
			}
		}
		if _, err := dst.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: opts}); err != nil {
			return n, fmt.Errorf("index %s : %w", name, err)
		}
		n++
	}
	return n, cur.Err()
}
