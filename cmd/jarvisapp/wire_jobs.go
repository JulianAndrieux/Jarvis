package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
	"github.com/JulianAndrieux/Jarvis/internal/store"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/watch"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// jobDeps : ce dont le gestionnaire des documents a besoin.
type jobDeps struct {
	Store     webapp.Store
	Folders   webapp.FolderStore
	Runner    pipeline.Pipeline
	Recorder  *changes.Recorder
	Changeset changes.ChangesetStore
	Stager    *changes.Stager
	Sandbox   sandboxSetup
	Docs      documentFlags
	Notifier  *notify.Service
}

// newJobManager assemble le gestionnaire des documents. Les crochets de fin
// de traitement (OnFinish, OnProcessed) sont posés ici, avant toute reprise
// (RecoverOrphaned) ; les abonnés s'ajoutent ensuite à jobFinishHooks.
func newJobManager(d jobDeps) (*webapp.JobManager, *jobFinishHooks) {
	jobs := webapp.NewJobManager(d.Store, d.Runner)
	hooks := &jobFinishHooks{}
	jobs.OnFinish = hooks.Call
	jobs.Folders = d.Folders
	jobs.Changes = d.Recorder
	jobs.Staged, jobs.Stager = d.Changeset, d.Stager
	jobs.Renderer = parsing.PdftoppmRenderer{Sandbox: d.Sandbox.SB}
	// Jalon 25 : conversion locale des fichiers non-PDF (LibreOffice ;
	// images : sips sur macOS, Go ailleurs). Sans LibreOffice, ces fichiers
	// échouent avec un message explicite — signalé dès le démarrage.
	jobs.Converter = &formats.LocalConverter{Sandbox: d.Sandbox.SB}
	jobs.WorkDir = d.Docs.WorkDir
	if d.Docs.OutDir != "" {
		hooks.Add(persistJobLocally(d.Docs.OutDir))
	}
	// Import en masse « stocker et indexer » : triage seul (texte natif),
	// jamais de modèle ; sa propre file et sa propre instance LibreOffice
	// (le convertisseur sérialise ses conversions — un document importé à la
	// main n'attend pas derrière des milliers de fichiers).
	jobs.Indexer = d.Runner
	jobs.IndexConverter = &formats.LocalConverter{ProfileDir: filepath.Join(os.TempDir(), "jarvis-libreoffice-bulk"), Sandbox: d.Sandbox.SB}
	jobs.IndexConcurrency = d.Docs.IndexConcurrency
	if d.Notifier != nil {
		jobs.OnProcessed = documentNotifier(d.Notifier)
	}
	return jobs, hooks
}

// conversionToolWarnings : les outils de conversion absents, dits au
// démarrage.
func conversionToolWarnings(lookPath func(string) (string, error), heicUp bool) []string {
	var out []string
	if _, err := lookPath("soffice"); err != nil {
		out = append(out, "ATTENTION — soffice (LibreOffice) introuvable : Word, Excel, PowerPoint, CSV et texte ne pourront pas être convertis (Linux : sudo apt install libreoffice ; macOS : brew install --cask libreoffice)")
	}
	if !heicUp {
		out = append(out, "ATTENTION — décodeur HEIC introuvable : les photos d'iPhone ne pourront pas être converties (sudo apt install libheif-examples)")
	}
	return out
}

// logConversionTools journalise conversionToolWarnings pour la machine.
func logConversionTools() {
	heicUp := projectinfo.BinaryCheck("sips", "heif-convert")(context.Background()).Health == projectinfo.Up
	for _, w := range conversionToolWarnings(exec.LookPath, heicUp) {
		log.Printf("jarvisapp: %s", w)
	}
}

// openNotifier : le flux des notifications (nil si désactivé).
func openNotifier(f *appFlags, uri string) (*notify.Service, error) {
	if !f.Notify.On {
		log.Printf("jarvisapp: notifications désactivées (--notifications=false)")
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := notify.NewMongoStore(ctx, uri, f.Mongo.DB, f.Mongo.Notifications, f.Mongo.NotificationSettings)
	if err != nil {
		return nil, fmt.Errorf("notifications : %w", err)
	}
	if err := st.EnsureIndexes(ctx); err != nil {
		log.Printf("jarvisapp: index des notifications : %v", err)
	}
	return &notify.Service{Store: st, Log: log.Printf, DefaultScope: tenancy.LocalScope()}, nil
}

// newWatcher : l'ingestion par dossier surveillé (--watch-dir).
func newWatcher(d documentFlags, jobs *webapp.JobManager) *watch.Watcher {
	env := tenancy.EnvID(d.WatchEnv)
	return &watch.Watcher{
		Dir:      d.WatchDir,
		Interval: d.WatchInterval,
		OnFile: func(ctx context.Context, relDir, filename string, content []byte) error {
			// Portée explicite : un fichier déposé dans un dossier n'a
			// pas de session, mais il a un environnement — sans lui, il
			// n'appartiendrait à personne. Son sous-dossier devient son
			// dossier dans la bibliothèque.
			ctx = tenancy.WithScope(ctx, tenancy.System(env))
			res, err := jobs.SubmitFile(ctx, webapp.Submission{Filename: filename, Content: content, Folder: "/" + relDir})
			if err != nil {
				return err
			}
			if res.Duplicate {
				return fmt.Errorf("%w dans %s", watch.ErrDuplicate, res.Path)
			}
			return nil
		},
		Backlog: func(ctx context.Context) (int, error) {
			ctx = tenancy.WithScope(ctx, tenancy.System(env))
			// Les indexations d'un import en masse (file séparée, sans
			// modèle) n'arrêtent pas le dossier surveillé.
			return jobs.Count(ctx, webapp.ListQuery{Status: webapp.StatusPending, ExcludeIndexOnly: true})
		},
		MaxBacklog: d.WatchMaxBacklog,
		Logf:       log.Printf,
	}
}

// persistJobLocally branche une copie locale additionnelle (internal/store,
// la même que `jarvis process --out-dir`) sur la fin de traitement d'un
// job web — utile pour inspecter/déboguer sans requêter MongoDB, ou comme
// filet de secours local. MongoDB (jobStore) reste la source de vérité.
func persistJobLocally(outDir string) func(webapp.Job) {
	return func(job webapp.Job) {
		if job.Status != webapp.StatusDone || job.Result == nil {
			return
		}
		// Un dossier par environnement : deux environnements peuvent porter
		// un document de même empreinte sans écrire l'un sur l'autre
		// (jalon 50).
		if job.Env != "" {
			outDir = filepath.Join(outDir, string(job.Env))
		}
		hash := job.SourceHash
		doc, pages := store.BuildRecords(hash, job.Filename, job.DocType, time.Now().UTC(), *job.Result)
		if err := store.WriteRecords(outDir, doc, pages); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: write records for %s: %v\n", job.Filename, err)
			return
		}
		entry := store.RunLogEntry{
			Timestamp:  doc.ProcessedAt,
			SourceHash: hash,
			SourcePath: job.Filename,
			DocType:    job.DocType,
			PagesTotal: len(pages),
		}
		for _, p := range pages {
			if p.Extraction != nil && p.Extraction.NeedsReview {
				entry.PagesNeedingReview++
			}
			if (p.Parsing != nil && p.Parsing.Failed) || (p.Extraction != nil && p.Extraction.Failed) {
				entry.PagesFailed++
			}
		}
		if err := store.AppendRunLog(outDir, hash, entry); err != nil {
			fmt.Fprintf(os.Stderr, "jarvisapp: append run log for %s: %v\n", job.Filename, err)
		}
	}
}
