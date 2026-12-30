package sysmon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// DBServer : un serveur MongoDB et son rôle (« en service », « réplique »,
// « repli »). Cloud : Atlas, dont l'espace se mesure contre un quota
// déclaré (dbStats n'en dit rien).
type DBServer struct {
	Name, Role string
	Cloud      bool
}

// DatabaseSize : une base et sa taille sur disque.
type DatabaseSize struct {
	Name string
	Size int64
}

// DBStats : le détail de dbStats, en octets. FSUsed/FSTotal : le système de
// fichiers du serveur (0 quand le serveur ne le dit pas, comme Atlas).
type DBStats struct {
	Data, Storage, Index, Objects, Collections int64
	FSUsed, FSTotal                            int64
}

// CollectionSize : une collection ($collStats). Others : ligne qui regroupe
// les collections au-delà des plus lourdes.
type CollectionSize struct {
	Name                        string
	Data, Storage, Index, Count int64
	Others                      bool
}

// Weight : ce que la collection occupe (stockage + index).
func (c CollectionSize) Weight() int64 { return c.Storage + c.Index }

// ServerSizes : ce qu'on sait d'un serveur.
type ServerSizes struct {
	Server      DBServer
	Databases   []DatabaseSize
	DB          string
	Jarvis      *DBStats
	Collections []CollectionSize
	// Note : une précision qui n'est pas une erreur (détail par collection
	// refusé par le palier Atlas…).
	Note string
	Err  string
	At   time.Time
}

// DBSizer : rend les tailles d'un serveur ; une erreur est dans Err.
type DBSizer interface {
	Sizes(ctx context.Context) ServerSizes
}

// num lit un nombre BSON quel que soit son type (int32, int64, double).
func num(raw bson.Raw, key string) int64 {
	v, err := raw.LookupErr(key)
	if err != nil {
		return 0
	}
	if n, ok := v.AsInt64OK(); ok {
		return n
	}
	if f, ok := v.AsFloat64OK(); ok {
		return int64(f)
	}
	return 0
}

// ParseDBStats lit la réponse de dbStats.
func ParseDBStats(raw bson.Raw) (DBStats, error) {
	if err := raw.Validate(); err != nil {
		return DBStats{}, fmt.Errorf("dbStats illisible : %w", err)
	}
	return DBStats{
		Data: num(raw, "dataSize"), Storage: num(raw, "storageSize"), Index: num(raw, "indexSize"),
		Objects: num(raw, "objects"), Collections: num(raw, "collections"),
		FSUsed: num(raw, "fsUsedSize"), FSTotal: num(raw, "fsTotalSize"),
	}, nil
}

// ParseCollStats lit un document de $collStats{storageStats:{}}.
func ParseCollStats(raw bson.Raw) (CollectionSize, error) {
	if err := raw.Validate(); err != nil {
		return CollectionSize{}, fmt.Errorf("$collStats illisible : %w", err)
	}
	ns, _ := raw.Lookup("ns").StringValueOK()
	if _, name, ok := strings.Cut(ns, "."); ok {
		ns = name
	}
	v, err := raw.LookupErr("storageStats")
	if err != nil {
		return CollectionSize{}, errors.New("$collStats : pas de storageStats")
	}
	st, ok := v.DocumentOK()
	if !ok {
		return CollectionSize{}, errors.New("$collStats : storageStats n'est pas un document")
	}
	return CollectionSize{
		Name: ns, Data: num(st, "size"), Count: num(st, "count"),
		Storage: num(st, "storageSize"), Index: num(st, "totalIndexSize"),
	}, nil
}

// TopCollections : les n plus lourdes, puis une ligne « N autres ».
func TopCollections(cols []CollectionSize, n int) []CollectionSize {
	out := append([]CollectionSize(nil), cols...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight() > out[j].Weight() })
	if n <= 0 || len(out) <= n {
		return out
	}
	rest := out[n:]
	other := CollectionSize{Name: fmt.Sprintf("%d autres", len(rest)), Others: true}
	for _, c := range rest {
		other.Data += c.Data
		other.Storage += c.Storage
		other.Index += c.Index
		other.Count += c.Count
	}
	return append(out[:n:n], other)
}

// MongoSizer interroge un serveur : liste des bases, dbStats de la base de
// Jarvis, $collStats de chaque collection. Ne lit que des métadonnées.
type MongoSizer struct {
	Server DBServer
	Client *mongo.Client
	DB     string
	TopN   int
}

// Sizes interroge le serveur.
func (m MongoSizer) Sizes(ctx context.Context) ServerSizes {
	out := ServerSizes{Server: m.Server, DB: m.DB, At: time.Now()}
	if m.Client == nil {
		out.Err = "pas de connexion configurée"
		return out
	}
	list, err := m.Client.ListDatabases(ctx, bson.D{})
	if err != nil {
		out.Err = "liste des bases : " + err.Error()
		return out
	}
	for _, d := range list.Databases {
		out.Databases = append(out.Databases, DatabaseSize{Name: d.Name, Size: d.SizeOnDisk})
	}
	sort.SliceStable(out.Databases, func(i, j int) bool { return out.Databases[i].Size > out.Databases[j].Size })
	if m.DB == "" {
		return out
	}
	db := m.Client.Database(m.DB)
	raw, err := db.RunCommand(ctx, bson.D{{Key: "dbStats", Value: 1}, {Key: "scale", Value: 1}, {Key: "freeStorage", Value: 1}}).Raw()
	if err != nil {
		out.Err = "dbStats : " + err.Error()
		return out
	}
	st, err := ParseDBStats(raw)
	if err != nil {
		out.Err = err.Error()
		return out
	}
	out.Jarvis = &st
	names, err := db.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		out.Note = "détail par collection indisponible : " + err.Error()
		return out
	}
	var cols []CollectionSize
	for _, name := range names {
		if strings.HasPrefix(name, "system.") {
			continue
		}
		c, err := collStats(ctx, db.Collection(name))
		if err != nil {
			out.Note = "détail par collection indisponible : " + err.Error()
			return out
		}
		c.Name = name
		cols = append(cols, c)
	}
	n := m.TopN
	if n <= 0 {
		n = 15
	}
	out.Collections = TopCollections(cols, n)
	return out
}

func collStats(ctx context.Context, c *mongo.Collection) (CollectionSize, error) {
	cur, err := c.Aggregate(ctx, mongo.Pipeline{{{Key: "$collStats", Value: bson.D{{Key: "storageStats", Value: bson.D{}}}}}})
	if err != nil {
		return CollectionSize{}, err
	}
	defer cur.Close(ctx)
	var total CollectionSize
	for cur.Next(ctx) {
		cs, err := ParseCollStats(cur.Current)
		if err != nil {
			return CollectionSize{}, err
		}
		// Plusieurs documents seulement sur une collection partitionnée.
		total.Data += cs.Data
		total.Storage += cs.Storage
		total.Index += cs.Index
		total.Count += cs.Count
	}
	return total, cur.Err()
}

// CachedSizer garde un résultat réussi TTL (60 s par défaut) : la page se
// rafraîchit, pas les statistiques du serveur à chaque fois. Un échec
// n'est jamais gardé.
type CachedSizer struct {
	Sizer DBSizer
	TTL   time.Duration
	Now   func() time.Time

	mu   sync.Mutex
	last ServerSizes
	at   time.Time
	ok   bool
}

// Sizes rend le résultat en cache ou interroge.
func (c *CachedSizer) Sizes(ctx context.Context) ServerSizes {
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	ttl := c.TTL
	if ttl <= 0 {
		ttl = time.Minute
	}
	c.mu.Lock()
	if c.ok && now().Sub(c.at) < ttl {
		s := c.last
		c.mu.Unlock()
		return s
	}
	c.mu.Unlock()
	s := c.Sizer.Sizes(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.Err == "" {
		c.last, c.at, c.ok = s, now(), true
	} else {
		c.ok = false
	}
	return s
}

// FakeSizer : un résultat fixé, pour les tests. Delay : bloque (jusqu'à
// l'annulation du contexte).
type FakeSizer struct {
	Result ServerSizes
	Delay  time.Duration
}

// Sizes rend Result.
func (f FakeSizer) Sizes(ctx context.Context) ServerSizes {
	if f.Delay > 0 {
		select {
		case <-time.After(f.Delay):
		case <-ctx.Done():
			r := f.Result
			r.Err = ctx.Err().Error()
			return r
		}
	}
	return f.Result
}
