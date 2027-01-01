package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
)

// Câblage de la base (jalon 57) : base locale prioritaire, Atlas en
// réplique, sauvegardes du soir. Choisie avant tout store : chacun reçoit
// l'URI retenue.

// dbWiring : la base retenue et ce qui tourne autour.
type dbWiring struct {
	Choice               dbChoice
	URI                  string // la base en service
	AtlasURI, LocalURI   string
	LocalOnly            []string
	Backups, FullBackups *backup.Service
	Replicator           *dbsync.Replicator
}

// dbChoiceMessage : la ligne de journal qui dit quelle base sert.
func dbChoiceMessage(c dbChoice) string {
	switch {
	case c.Local && c.Plan.StartReplication:
		return "base : locale, Atlas en réplique"
	case c.Local:
		return "base : locale (réplication vers Atlas inactive)"
	case c.Fallback:
		return fmt.Sprintf("ATTENTION — base locale injoignable (%v) : Atlas utilisé, réplication coupée ; la base locale sera resynchronisée depuis Atlas au prochain démarrage où elle répondra", c.LocalErr)
	default:
		return "base : Atlas (pas de base locale configurée)"
	}
}

// backupPlan : où et quand sauvegarder.
type backupPlan struct {
	Dir, FullDir string
	LightSkip    []string
	Hour, Minute int
	FullHour     int
}

// planBackups lit les options des sauvegardes. La complète a lieu une heure
// après la quotidienne : jamais deux mongodump de front.
func planBackups(b backupFlags, home string) (backupPlan, error) {
	hour, minute, err := backup.ParseClock(b.Time)
	if err != nil {
		return backupPlan{}, fmt.Errorf("--backup-time : %w", err)
	}
	dir := b.Dir
	if dir == "" {
		dir = filepath.Join(home, ".jarvis", "backups")
	}
	p := backupPlan{Dir: dir, FullDir: filepath.Join(dir, "complet"), Hour: hour, Minute: minute, FullHour: (hour + 1) % 24}
	if b.FullDays > 0 {
		p.LightSkip = splitNames(b.LightSkip)
	}
	return p, nil
}

// wireDatabase choisit la base, prépare les sauvegardes, initialise la base
// locale depuis Atlas si besoin et lance la réplication.
func wireDatabase(lc *lifecycle, f *appFlags, mongoConn, home string) (dbWiring, error) {
	w := dbWiring{AtlasURI: mongoConn, LocalURI: mongoLocalURI(f.Mongo.LocalURI, os.Getenv)}
	marker := dbsync.FallbackMarker{Path: f.Mongo.FallbackMarker}
	dbCtx, cancelDB := context.WithTimeout(context.Background(), 90*time.Second)
	choice, err := resolveDatabase(dbCtx, dbConfig{AtlasURI: w.AtlasURI, LocalURI: w.LocalURI, Sync: f.Mongo.Sync, Marker: marker},
		patientPing(pingMongo, w.LocalURI, time.Minute, 2*time.Second), loadSyncState(w.LocalURI, f.Mongo.DB))
	cancelDB()
	if err != nil {
		return w, fmt.Errorf("base de données : %w", err)
	}
	w.Choice, w.URI = choice, choice.URI
	log.Printf("jarvisapp: %s", dbChoiceMessage(choice))
	w.LocalOnly = splitNames(f.Mongo.LocalOnly)
	b := f.Backup
	if b.On {
		plan, err := planBackups(b, home)
		if err != nil {
			return w, err
		}
		// La base en service est celle qu'on sauvegarde (Atlas pendant un repli).
		w.Backups, err = newBackupService(w.URI, f.Mongo.DB, plan.Dir, plan.LightSkip, b.Keep, plan.Hour, plan.Minute, b.Mongodump, b.UploadCmd, log.Printf)
		if err != nil {
			log.Printf("jarvisapp: ATTENTION — sauvegardes désactivées : %v", err)
			w.Backups = nil
		} else if b.FullDays > 0 {
			w.FullBackups, err = newBackupService(w.URI, f.Mongo.DB, plan.FullDir, nil, b.FullKeep, plan.FullHour, plan.Minute, b.Mongodump, "", log.Printf)
			if err != nil {
				log.Printf("jarvisapp: ATTENTION — sauvegardes complètes désactivées : %v", err)
				w.FullBackups = nil
			} else {
				w.FullBackups.EveryDays = b.FullDays
			}
		}
	}
	if choice.Plan.SeedFromAtlas {
		var backupNow func(context.Context) (backup.Result, error)
		if w.Backups != nil {
			backupNow = w.Backups.RunOnce
		}
		if err := seedLocal(context.Background(), w.AtlasURI, w.LocalURI, f.Mongo.DB, w.LocalOnly, choice.Plan, backupNow, log.Printf); err != nil {
			return w, fmt.Errorf("initialisation de la base locale depuis Atlas : %w (rien n'est supprimé d'Atlas ; relancer reprend la copie)", err)
		}
	}
	if choice.Plan.RemoveFallbackMarker {
		if err := marker.Remove(); err != nil {
			log.Printf("jarvisapp: marqueur de repli %s : %v", marker.Path, err)
		}
	}
	if choice.Plan.StartReplication {
		w.Replicator, err = startReplication(w.LocalURI, w.AtlasURI, f.Mongo.DB, w.LocalOnly, log.Printf)
		if err != nil {
			log.Printf("jarvisapp: ATTENTION — réplication vers Atlas : %v", err)
			w.Replicator = nil
		} else {
			r := w.Replicator
			lc.Go("réplication", func(ctx context.Context) { r.Run(ctx) })
		}
	}
	if w.FullBackups != nil {
		lc.Go("sauvegarde complète", w.FullBackups.Run)
		log.Printf("jarvisapp: sauvegarde complète tous les %d jours dans %s (%d gardées)", b.FullDays, w.FullBackups.Dir, w.FullBackups.Keep)
	}
	if w.Backups != nil {
		lc.Go("sauvegarde", w.Backups.Run)
		upload := "envoi non configuré"
		if w.Backups.Uploader != nil {
			upload = "envoi configuré"
		}
		log.Printf("jarvisapp: sauvegarde quotidienne à %s dans %s (%d gardées, %s)", b.Time, w.Backups.Dir, w.Backups.Keep, upload)
	}
	return w, nil
}
