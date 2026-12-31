package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
)

// Ticket « MongoDB » (jalon 57) : Jarvis utilise en priorité la base
// locale du serveur ; Atlas en est une réplique, tenue à jour par Jarvis ;
// une sauvegarde compressée part chaque soir.

// mongoLocalURI : l'option --mongo-local-uri si elle est donnée, sinon
// MONGO_LOCAL_URI. Vide : pas de base locale (Atlas seul, comme avant).
func mongoLocalURI(flagValue string, getenv func(string) string) string {
	if flagValue != "" {
		return flagValue
	}
	return getenv("MONGO_LOCAL_URI")
}

// dbConfig : ce que le démarrage sait des bases.
type dbConfig struct {
	AtlasURI, LocalURI string
	// Sync : réplication activée (--db-sync) ; faux pour les instances de
	// contrôle.
	Sync   bool
	Marker dbsync.FallbackMarker
}

// dbChoice : la base que les stores utilisent, et ce qu'il reste à faire.
type dbChoice struct {
	URI      string
	Local    bool
	Fallback bool
	Plan     dbsync.Plan
	// LocalErr : pourquoi la base locale n'est pas utilisée (repli).
	LocalErr error
}

// pingTimeout : délai de la sonde de chaque base au démarrage.
const pingTimeout = 5 * time.Second

// resolveDatabase sonde les deux bases et choisit. Repli sur Atlas : le
// marqueur est écrit ici, pour que le démarrage suivant resynchronise la
// base locale depuis Atlas (qui aura fait foi entre-temps).
func resolveDatabase(ctx context.Context, cfg dbConfig, ping func(ctx context.Context, uri string) error, loadState func(ctx context.Context) (*dbsync.State, error)) (dbChoice, error) {
	in := dbsync.Inputs{LocalConfigured: cfg.LocalURI != "", Sync: cfg.Sync, Marker: cfg.Marker.Path != "" && cfg.Marker.Exists()}
	if in.AtlasErr = ping(ctx, cfg.AtlasURI); in.AtlasErr == nil {
		in.AtlasOK = true
	}
	if in.LocalConfigured {
		if in.LocalErr = ping(ctx, cfg.LocalURI); in.LocalErr == nil {
			st, err := loadState(ctx)
			if err != nil {
				in.LocalErr = fmt.Errorf("état de la réplication illisible : %w", err)
			} else {
				in.LocalOK, in.State = true, st
			}
		}
	}
	plan, err := dbsync.Decide(in)
	if err != nil {
		return dbChoice{}, err
	}
	c := dbChoice{URI: cfg.AtlasURI, Plan: plan}
	if plan.UseLocal {
		c.URI, c.Local = cfg.LocalURI, true
	} else if in.LocalConfigured {
		c.Fallback, c.LocalErr = true, in.LocalErr
	}
	if plan.WriteFallbackMarker && cfg.Marker.Path != "" {
		reason := "base locale injoignable"
		if in.LocalErr != nil {
			reason += " : " + in.LocalErr.Error()
		}
		if err := cfg.Marker.Write(time.Now(), reason); err != nil {
			return c, fmt.Errorf("marqueur de repli %s : %w", cfg.Marker.Path, err)
		}
	}
	return c, nil
}

// connectMongo : un client connecté et sondé.
func connectMongo(ctx context.Context, uri string) (*mongo.Client, error) {
	c, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return nil, err
	}
	pctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := c.Ping(pctx, nil); err != nil {
		c.Disconnect(context.Background())
		return nil, err
	}
	return c, nil
}

// pingMongo : la base répond.
func pingMongo(ctx context.Context, uri string) error {
	c, err := connectMongo(ctx, uri)
	if err != nil {
		return err
	}
	return c.Disconnect(context.Background())
}

// patientPing : ping, retenté pendant wait pour uri seulement. Au démarrage
// de la machine, mongod peut répondre après Jarvis : sans attendre, Jarvis
// partirait sur Atlas, où les documents ne sont pas tous.
func patientPing(ping func(context.Context, string) error, uri string, wait, every time.Duration) func(context.Context, string) error {
	return func(ctx context.Context, u string) error {
		err := ping(ctx, u)
		if u != uri {
			return err
		}
		for deadline := time.Now().Add(wait); err != nil && time.Now().Before(deadline); err = ping(ctx, u) {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(every):
			}
		}
		return err
	}
}

// splitNames : « a, b » → [a b].
func splitNames(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// loadSyncState lit l'état de la réplication dans la base locale.
func loadSyncState(uri, db string) func(ctx context.Context) (*dbsync.State, error) {
	return func(ctx context.Context) (*dbsync.State, error) {
		c, err := connectMongo(ctx, uri)
		if err != nil {
			return nil, err
		}
		defer c.Disconnect(context.Background())
		return dbsync.NewMongoStateStore(c.Database(db)).Load(ctx)
	}
}

// seedLocal : la base locale mise en accord avec Atlas (première mise en
// service, retour après un repli). Une base locale qui contient déjà des
// données est sauvegardée d'abord : des écritures jamais répliquées
// seraient sinon perdues. Puis un point de départ du flux est enregistré :
// la réplication reprend là, sans rejouer le seed vers Atlas.
func seedLocal(ctx context.Context, atlasURI, localURI, dbName string, localOnly []string, plan dbsync.Plan, backupNow func(ctx context.Context) (backup.Result, error), logf func(string, ...any)) error {
	local, err := connectMongo(ctx, localURI)
	if err != nil {
		return err
	}
	defer local.Disconnect(context.Background())
	atlas, err := connectMongo(ctx, atlasURI)
	if err != nil {
		return err
	}
	defer atlas.Disconnect(context.Background())
	ldb, adb := local.Database(dbName), atlas.Database(dbName)

	hasData := plan.BackupBeforeSeed
	if !hasData {
		names, err := ldb.ListCollectionNames(ctx, map[string]any{})
		if err != nil {
			return err
		}
		for _, n := range names {
			if dbsync.Replicated(n) {
				hasData = true
				break
			}
		}
	}
	if hasData {
		if backupNow == nil {
			return errors.New("sauvegarde impossible avant le seed (mongodump introuvable ou --backup=false) : seed refusé, la base locale contient des données")
		}
		res, err := backupNow(ctx)
		if err != nil {
			return fmt.Errorf("sauvegarde avant le seed : %w", err)
		}
		logf("jarvisapp: base locale sauvegardée avant sa resynchronisation : %s (restaurable par mongorestore --archive=%s --gzip)", res.Path, res.Path)
	}

	start := time.Now()
	logf("jarvisapp: base locale : initialisation depuis Atlas…")
	rep, err := dbsync.Mirror(ctx, adb, ldb, dbsync.Online(localOnly), 0, logf)
	if err != nil {
		return fmt.Errorf("seed depuis Atlas : %w", err)
	}
	// Les documents ne sont plus tenus à jour sur Atlas : on n'y prend que ce
	// qui manque, sans jamais remplacer ni supprimer les documents locaux.
	n, err := dbsync.Fill(ctx, adb, ldb, localOnly, 50)
	if err != nil {
		return fmt.Errorf("seed des documents depuis Atlas : %w", err)
	}
	logf("jarvisapp: documents absents de la base locale repris d'Atlas : %d enregistrement(s)", n)
	logf("jarvisapp: base locale initialisée depuis Atlas : %d collection(s), %d document(s) copiés, %d supprimé(s), %d index, en %s",
		rep.Collections, rep.Upserted, rep.Deleted, rep.Indexes, time.Since(start).Round(time.Second))
	token, err := dbsync.CurrentToken(ctx, dbsync.MongoOpener{DB: ldb, LocalOnly: localOnly})
	if err != nil {
		// Sans point de départ, le réplicateur fera une convergence complète
		// local → Atlas dès que le flux sera disponible : rien ne se perd.
		logf("jarvisapp: ATTENTION — flux des modifications indisponible (la base locale doit être un replica set, cf. docs/base-locale.md) : %v", err)
		token = nil
	}
	return dbsync.NewMongoStateStore(ldb).Save(ctx, dbsync.State{ResumeToken: token, SeededAt: time.Now()})
}

// startReplication prépare le réplicateur local → Atlas ; l'appelant lance
// r.Run (par lc.Go : il s'arrête avec l'application).
func startReplication(localURI, atlasURI, dbName string, localOnly []string, logf func(string, ...any)) (*dbsync.Replicator, error) {
	local, err := mongo.Connect(options.Client().ApplyURI(localURI))
	if err != nil {
		return nil, err
	}
	// Atlas peut être injoignable maintenant : le client se reconnecte, le
	// réplicateur retente.
	atlas, err := mongo.Connect(options.Client().ApplyURI(atlasURI))
	if err != nil {
		local.Disconnect(context.Background())
		return nil, err
	}
	ldb, adb := local.Database(dbName), atlas.Database(dbName)
	r := &dbsync.Replicator{
		Opener: dbsync.MongoOpener{DB: ldb, LocalOnly: localOnly},
		Target: dbsync.MongoTarget{DB: adb},
		State:  dbsync.NewMongoStateStore(ldb),
		Resync: func(ctx context.Context) error {
			rep, err := dbsync.Mirror(ctx, ldb, adb, dbsync.Online(localOnly), 0, nil)
			if err == nil {
				logf("jarvisapp: Atlas remis en accord avec la base locale : %d document(s), %d supprimé(s)", rep.Upserted, rep.Deleted)
			}
			return err
		},
		Logf: logf,
	}
	return r, nil
}

// newBackupService : les sauvegardes de la base uri (la base en service).
// mongodump introuvable : nil et la raison. skip : collections laissées de
// côté en plus de celles des instances de contrôle.
func newBackupService(uri, dbName, dir string, skip []string, keep, hour, minute int, mongodumpBin, uploadCmd string, logf func(string, ...any)) (*backup.Service, error) {
	bin := mongodumpBin
	if bin == "" {
		bin = "mongodump"
	}
	bin, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("mongodump introuvable (paquet mongodb-database-tools) : %w", err)
	}
	args, err := backup.ParseCommand(uploadCmd)
	if err != nil {
		return nil, err
	}
	s := &backup.Service{
		Dir: dir, Keep: keep, Hour: hour, Minute: minute,
		Dumper: backup.MongodumpDumper{Bin: bin, URI: uri, Database: dbName, Exclude: excludedCollections(uri, dbName, skip)},
		Logf:   logf,
	}
	if args != nil {
		s.Uploader = backup.CommandUploader{Args: args}
	}
	return s, nil
}

// excludedCollections : les collections de la base à laisser hors des
// sauvegardes (instances de contrôle), relues à chaque sauvegarde.
func excludedCollections(uri, dbName string, skip []string) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		c, err := connectMongo(ctx, uri)
		if err != nil {
			return nil, err
		}
		defer c.Disconnect(context.Background())
		names, err := c.Database(dbName).ListCollectionNames(ctx, map[string]any{})
		if err != nil {
			return nil, err
		}
		var out []string
		for _, n := range names {
			if slices.Contains(skip, n) || !dbsync.Replicated(n) && n != dbsync.StateCollection {
				out = append(out, n)
			}
		}
		return out, nil
	}
}

// replicationDetail : l'état de la réplique, pour l'Admin.
func replicationDetail(now time.Time, st dbsync.Status, fallback bool) (string, error) {
	if fallback {
		return "", errors.New("coupée : base locale injoignable, Atlas sert en repli")
	}
	if st.LastError != "" {
		return "", fmt.Errorf("%s (depuis %s)", st.LastError, st.LastErrorSince.Format("15:04"))
	}
	if !st.Running {
		return "", errors.New("réplication arrêtée")
	}
	if st.LastAppliedAt.IsZero() {
		return "à jour · aucun événement depuis le démarrage", nil
	}
	return fmt.Sprintf("à jour · dernier événement il y a %s · %d appliqué(s)", ago(now.Sub(st.LastAppliedAt)), st.Applied), nil
}

// ago : une durée lisible.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	default:
		return fmt.Sprintf("%d j", int(d.Hours()/24))
	}
}

// backupDetail : l'état des sauvegardes, pour l'Admin.
func backupDetail(st backup.Status) (string, error) {
	last := st.LastSuccess
	if st.LastError != "" && (last == nil || st.LastAttemptAt.After(last.At)) {
		return "", fmt.Errorf("échec le %s : %s", st.LastAttemptAt.Format("02/01 15:04"), firstLine(st.LastError, 200))
	}
	if last == nil {
		return "aucune sauvegarde encore", nil
	}
	detail := fmt.Sprintf("dernière le %s · %.1f Mo", last.At.Format("02/01 15:04"), float64(last.Size)/(1<<20))
	switch {
	case last.UploadError != "":
		return "", fmt.Errorf("%s · gardée sur le serveur, envoi en échec : %s", detail, firstLine(last.UploadError, 200))
	case last.Uploaded:
		detail += " · envoyée"
	case !st.UploadConfigured:
		detail += " · envoi non configuré"
	}
	return detail, nil
}
