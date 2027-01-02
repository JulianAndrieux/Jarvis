package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/cameras"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// serverDeps : ce que le serveur HTTP reçoit à sa construction.
type serverDeps struct {
	Limits     *usagelimit.Tracker
	Jobs       *webapp.JobManager
	Types      *doctype.Registry
	ModuleDir  string
	Tickets    *tickets.Manager
	Agents     *agents.Registry
	NotesStore notes.Store
	Projects   projects.Store
	Recorder   *changes.Recorder
	Changeset  changes.ChangesetStore
	Stager     *changes.Stager
	Mail       *mail.Service
	Journal    changes.Journal
	Calendar   *calendar.Service
	Notifier   *notify.Service
	CamerasURL string
	Features   *features.Service
}

// newServer assemble le serveur. Les notifications des tickets sont posées
// ici, avant le règlement d'un déploiement en attente, pour que sa
// confirmation soit annoncée.
func newServer(d serverDeps) (*Server, error) {
	srv := &Server{ClaudeLimits: d.Limits, Jobs: d.Jobs, Registry: d.Types, ModuleDir: d.ModuleDir, Tickets: d.Tickets, Agents: d.Agents,
		Notes: &notes.Service{Store: d.NotesStore, Changes: d.Recorder, Staged: d.Changeset, Stager: d.Stager}, Mail: d.Mail, Journal: d.Journal, Calendar: d.Calendar, Features: d.Features,
		Projects: &projects.Service{Store: d.Projects, Changes: d.Recorder, Staged: d.Changeset, Stager: d.Stager, DefaultScope: tenancy.LocalScope()}}
	if d.Notifier != nil {
		srv.Notify = d.Notifier
		if d.Tickets != nil {
			d.Tickets.OnStatus = ticketNotifier(d.Notifier)
		}
	}
	if d.CamerasURL != "" {
		cams, err := cameras.New(d.CamerasURL)
		if err != nil {
			return nil, err
		}
		srv.Cameras = cams
	}
	return srv, nil
}

// infraDeps : ce que l'Admin (Architecture, Supervision) montre.
type infraDeps struct {
	F         *appFlags
	Home      string
	ModuleDir string
	DB        dbWiring
	Tickets   ticketWiring
}

// attachInfra : état de la base, sauvegardes, schéma d'infrastructure et
// supervision. La session de disponibilité s'ouvre avant l'écoute.
func attachInfra(lc *lifecycle, srv *Server, d infraDeps) {
	f := d.F
	if f.Agent.Dev {
		srv.Unpushed = d.Tickets.Git.Unpushed
	}
	// Jamais un pointeur nil dans l'interface : l'Admin le croirait actif.
	if d.DB.Replicator != nil {
		srv.DBSync = d.DB.Replicator
	}
	if d.DB.Backups != nil {
		srv.Backups = d.DB.Backups
	}
	if d.DB.FullBackups != nil {
		srv.FullBackups = d.DB.FullBackups
	}
	choice := d.DB.Choice
	srv.Infra = srv.buildInfra(InfraConfig{
		Addr:   f.HTTP.Addr,
		VLMURL: f.Models.VLMURL, VLMModel: f.Models.VLMModel,
		LLMURL: f.Models.LLMURL, LLMModel: f.Models.LLMModel,
		AgentURL: f.Agent.URL, AgentModel: f.Agent.Model,
		MongoDB: f.Mongo.DB, JobsCollection: f.Mongo.Jobs, TicketsCol: f.Mongo.Tickets,
		WatchDir: f.Docs.WatchDir, OutDir: f.Docs.OutDir, WorktreesDir: d.Tickets.WorktreesRoot,
		AgentDev: f.Agent.Dev,
		DBLocal:  choice.Local, DBFallback: choice.Fallback,
		DBOnThisMachine:  mongoOnThisMachine(mongoURI(f.Mongo.URI, os.Getenv)),
		TestInstanceFile: jarvisFile("test-instance.json"),
	})
	if f.Monitor.On {
		parts := startMonitoring(lc.Context(), monitorConfig{
			Enabled: true, Interval: f.Monitor.Interval, AvailabilityFile: f.Monitor.AvailabilityFile,
			Home: d.Home, ModuleDir: d.ModuleDir, WorkDir: f.Docs.WorkDir, NvidiaSMI: f.Monitor.NvidiaSMI,
			Go: func(fn func(context.Context)) { lc.Go("supervision", fn) },
		}, log.Printf)
		srv.SysMon, srv.Availability, srv.DirSizes = parts.SysMon, parts.Availability, parts.DirSizes
		srv.Volumes, srv.WSL = parts.Volumes, parts.WSL
		srv.DBSizers = monitorSizers(monitorServerPlan(d.DB.LocalURI, d.DB.AtlasURI, choice.Local, choice.Fallback), f.Mongo.DB, log.Printf)
		srv.AtlasQuota = f.Monitor.AtlasQuotaMB << 20
	}
}

// moduleRoot : la racine du module analysé (--module-dir, sinon le
// répertoire courant), qui doit contenir go.mod.
func moduleRoot(flagValue string) (string, error) {
	dir := flagValue
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("répertoire courant : %w", err)
		}
		dir = wd
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("chemin absolu de %s : %w", dir, err)
	}
	if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
		return "", fmt.Errorf("pas de go.mod dans %s (--module-dir doit pointer sur la racine du module) : %w", abs, err)
	}
	return abs, nil
}

// ticketLoopKind : la boucle de fond des tickets — la relève, ou, sans
// relève des brouillons, la seule reprise des tickets en pause (limite
// d'usage de Claude) et de ceux mis en file, pour qu'ils démarrent quand
// même seuls.
func ticketLoopKind(pickup time.Duration, m *tickets.Manager) string {
	switch {
	case pickup > 0:
		return "pickup"
	case m.Claude != nil || m.Developer != nil:
		return "resumes"
	}
	return ""
}

// startDeps : ce qui démarre une fois l'application à l'écoute.
type startDeps struct {
	F         *appFlags
	ModuleDir string
	Tickets   ticketWiring
	Scheduler *assistant.Scheduler
}

// startAfterListen : une fois l'application à l'écoute — un déploiement en
// attente ne se confirme qu'une fois la nouvelle version capable de
// répondre —, dans l'ordre : règlement du déploiement, tickets restés en
// cours (un déploiement réglé n'est plus orphelin), tickets de l'audit,
// agent sécurité, consignes planifiées, relève.
func startAfterListen(lc *lifecycle, d startDeps) {
	f, m, git := d.F, d.Tickets.Manager, d.Tickets.Git
	if msg, err := settleDeployment(context.Background(), f.Agent.DeployMarker, m, git); err != nil {
		log.Printf("jarvisapp: déploiement en attente : %v", err)
	} else if msg != "" {
		log.Printf("jarvisapp: %s", msg)
	}
	if n, err := m.RecoverOrphaned(context.Background()); err != nil {
		log.Printf("jarvisapp: tickets orphelins : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d ticket(s) en cours au redémarrage (échec, revue ou déploiement repris : voir leur fil)", n)
	}
	if f.Tickets.AuditTickets {
		// Avant la relève : elle ne doit pas prendre un brouillon en cours
		// de création.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		res, err := seedAuditTickets(ctx, m, filepath.Join(d.ModuleDir, f.Tickets.AuditDoc))
		cancel()
		if len(res.Created) > 0 {
			log.Printf("jarvisapp: tickets de l'audit : %d créé(s) (%d non lancé(s), laissés à la relève), %d déjà présent(s)", len(res.Created), len(res.NotStarted), len(res.Skipped))
		}
		if err != nil {
			log.Printf("jarvisapp: tickets de l'audit : %v", err)
		}
	}
	startSecurityAudit(lc, d.Tickets.SecAudit, f.Tickets)
	if d.Scheduler != nil {
		// Le premier passage rattrape ce qui a été manqué pendant l'arrêt
		// (moins de 12 h), puis une fois par minute.
		lc.Go("consignes planifiées", d.Scheduler.Run)
		log.Printf("jarvisapp: consignes planifiées actives (fuseau %s)", time.Local)
	}
	switch ticketLoopKind(f.Tickets.Pickup, m) {
	case "pickup":
		interval := f.Tickets.Pickup
		lc.Go("relève des tickets", func(ctx context.Context) { m.RunPickUp(ctx, interval) })
		log.Printf("jarvisapp: relève des tickets toutes les %s", interval)
	case "resumes":
		lc.Go("reprise des tickets", func(ctx context.Context) { m.RunResumes(ctx, 5*time.Minute) })
	}
}

// startSecurityAudit : l'agent sécurité, s'il existe.
func startSecurityAudit(lc *lifecycle, s *secaudit.Service, tk ticketFlags) {
	if s != nil {
		lc.Go("agent sécurité", s.Run)
		log.Printf("jarvisapp: agent sécurité : réveil toutes les %s (audit si main a changé, complet toutes les %s)", tk.SecurityAuditInterval, tk.SecurityAuditMaxAge)
	} else if tk.SecurityAudit {
		log.Printf("jarvisapp: agent sécurité inactif (Claude Code introuvable)")
	}
}
