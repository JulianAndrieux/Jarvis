// Command jarvisapp est l'application web unique de Jarvis : upload et
// suivi de documents (le pipeline triage -> parsing -> extraction) et
// navigateur de code/tests façon Smalltalk / Glamorous Toolkit, sur un
// seul port. Remplace les deux anciens binaires cmd/jarvisweb et
// cmd/codebrowser — voir CLAUDE.md, jalon 13.
//
// Les jobs (documents uploadés, statut, résultat) sont persistés dans
// MongoDB (Atlas en production) — voir CLAUDE.md pour la portée de
// l'exception explicite à "aucune donnée ne sort de la machine" que ça
// représente. L'inférence (VLM, LLM), elle, continue de tourner en local
// via les serveurs pointés par --vlm-url/--llm-url.
//
// main.go ne garde que l'enchaînement du démarrage (audit QUA-02) : les
// options sont dans flags.go, par domaine, et chaque câblage dans un
// wire_*.go testé. L'ordre des étapes, lui, est porteur (voir les
// commentaires de run) : ne pas le changer sans raison.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

//go:embed static
var staticFS embed.FS

func main() {
	f := registerFlags(flag.CommandLine)
	flag.Parse()
	if err := run(f); err != nil {
		log.Fatalf("jarvisapp: %v", err)
	}
}

// run démarre l'application et rend la main à l'arrêt.
func run(f *appFlags) error {
	mongoConn, err := f.check(os.Getenv)
	if err != nil {
		return err
	}
	// Arrêt propre (audit SEC-07, QUA-03) : contexte racine annulé sur
	// SIGTERM/SIGINT et avant le redémarrage d'un déploiement ; les boucles
	// de fond passent par lc.Go et sont attendues 10 s au plus.
	lc := newLifecycle(context.Background(), lifecycleConfig{Logf: log.Printf})
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	lc.HandleSignals(sigCh)
	home, _ := os.UserHomeDir()
	tightenJarvisDir(home, log.Printf) // SEC-11, avant le lien de secours
	sb, err := setupSandbox(lc.Context(), f.Sandbox, home)
	if err != nil {
		return err
	}
	log.Printf("jarvisapp: %s", sb.Message)
	f.resolve(home)

	// Base locale prioritaire, Atlas en réplique, sauvegarde du soir
	// (jalon 57). Choisie avant tout store : chacun reçoit l'URI retenue.
	db, err := wireDatabase(lc, f, mongoConn, home)
	if err != nil {
		return err
	}
	st, err := openStores(f, db.URI)
	if err != nil {
		return err
	}
	registry := doctype.NewDefaultRegistry()
	llmClient := newLLMClient(f.Models)
	runner := newPipeline(f.Models, llmClient, st.Agents, registry, sb)

	// Notifications : un flux d'événements par user, sondé par la page.
	// Construit avant toute reprise de travail, pour que les crochets soient
	// en place (un traitement relancé au démarrage n'a pas de demandeur et
	// ne notifie pas, voulu).
	notifier, err := openNotifier(f, db.URI)
	if err != nil {
		return err
	}
	// OnFinish et OnProcessed posés ici, avant tout traitement
	// (RecoverOrphaned en relance), les abonnés ajoutés ensuite.
	jobs, jobHooks := newJobManager(jobDeps{
		Store: st.Jobs, Folders: st.Folders, Runner: runner, Recorder: st.Recorder,
		Changeset: st.Changeset, Stager: st.Stager, Sandbox: sb, Docs: f.Docs, Notifier: notifier,
	})
	logConversionTools()

	// Tout job encore "pending"/"running" ici appartenait forcément à un
	// process précédent (ce process vient de démarrer) — il ne peut par
	// construction jamais aboutir, cf. CLAUDE.md jalon 20. Les indexations de
	// l'import en masse, elles, sont relancées (sans modèle : la Gate, posée
	// plus loin, ne les concerne pas).
	if n, err := jobs.RecoverOrphaned(context.Background()); err != nil {
		log.Printf("jarvisapp: récupération des jobs orphelins : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d job(s) laissé(s) en cours par un précédent démarrage, marqué(s) en échec", n)
	}
	if f.Docs.WatchDir != "" {
		w := newWatcher(f.Docs, jobs)
		lc.Go("dossier surveillé", func(ctx context.Context) {
			if err := w.Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("jarvisapp: watcher arrêté: %v", err)
			}
		})
		log.Printf("jarvisapp: ingestion automatique depuis %s (toutes les %s)", f.Docs.WatchDir, f.Docs.WatchInterval)
	}

	dir, err := moduleRoot(f.HTTP.ModuleDir)
	if err != nil {
		return err
	}

	// La file des modèles, partagée par les documents et les tickets :
	// posée après RecoverOrphaned.
	modelGate, modelProfiles, err := newModelGate(f.Models.ModelsFile)
	if err != nil {
		return err
	}
	if f.Models.ModelsFile != "" {
		lc.Go("modèles de documents", warmDocumentModels(modelGate))
		log.Printf("jarvisapp: bascule des modèles activée (%s)", f.Models.ModelsFile)
	}
	jobs.Gate = modelGate

	// Emails : relève périodique, tri par le LLM des documents dans la
	// file des modèles (profil documents).
	secretKey, err := secretbox.LoadOrCreateKey(defaultSecretKey())
	if err != nil {
		return fmt.Errorf("clé de chiffrement locale : %w", err)
	}
	mailService := newMailService(mailDeps{
		Flags: f.Mail, WorkDir: f.Docs.WorkDir, LLMModel: f.Models.LLMModel, Key: secretKey,
		Store: st.Mail, Stager: st.Stager, LLM: llmClient, Agents: st.Agents, Gate: modelGate, Sandbox: sb,
	})
	if f.Mail.Config != "" {
		lc.Go("emails", mailService.Run)
		log.Printf("jarvisapp: emails : relève toutes les %s (configuration %s)", f.Mail.Interval, f.Mail.Config)
	} else {
		log.Printf("jarvisapp: emails : relève désactivée (--mail-config vide)")
	}
	// Agendas ICS : téléchargés (GET https) et gardés en mémoire seulement.
	calendarService := newCalendarService(f.Mail, secretKey)
	if calendarService != nil {
		lc.Go("agenda", calendarService.Run)
		log.Printf("jarvisapp: agenda : rafraîchi toutes les %s (configuration %s)", f.Mail.CalendarInterval, f.Mail.CalendarConfig)
	} else {
		log.Printf("jarvisapp: agenda : désactivé (--calendar-config vide)")
	}

	// Tickets : analyse, développement, relecture, déploiement, Claude Code.
	ticketStore, err := openTicketStore(f, db.URI)
	if err != nil {
		return err
	}
	// Limite d'usage de Claude : une seule pause, vue par les tickets,
	// l'assistant, la barre latérale et la page Assistant.
	claudeLimits := &usagelimit.Tracker{}
	tw, err := wireTickets(ticketDeps{
		F: f, Dir: dir, Home: home, Store: ticketStore, Gate: modelGate, Agents: st.Agents,
		Sandbox: sb, Limits: claudeLimits, Jobs: jobs, Notifier: notifier, Lc: lc,
	})
	if err != nil {
		return err
	}

	srv, err := newServer(serverDeps{
		Limits: claudeLimits, Jobs: jobs, Types: registry, ModuleDir: dir, Tickets: tw.Manager, Agents: st.Agents,
		NotesStore: st.Notes, Projects: st.Projects, Recorder: st.Recorder, Changeset: st.Changeset, Stager: st.Stager,
		Mail: mailService, Journal: st.Journal, Calendar: calendarService, Notifier: notifier, CamerasURL: f.HTTP.CamerasURL,
	})
	if err != nil {
		return err
	}
	if err := wireMarkets(lc, srv, f, db.URI, collectorDeps{
		LLM: llmClient, LLMModel: f.Models.LLMModel, Prompt: st.Agents.PromptFunc(agents.MarketKeywords),
		Gate: modelGate, Watched: st.Trading, WatchEnv: f.Docs.WatchEnv,
	}); err != nil {
		return err
	}
	if err := wireAssistant(lc, srv, f, db.URI, assistantWiring{
		Limits: claudeLimits, Sandbox: sb, Gate: modelGate, Profiles: modelProfiles,
		Jobs: jobs, Mail: mailService, Calendar: calendarService, Agents: st.Agents,
		Validation: st.Changeset != nil, Notifier: notifier, Hooks: jobHooks,
	}); err != nil {
		return err
	}
	wireCommitter(srv, st.Changeset, st.Stager, commitBases{
		Notes: st.Notes, Jobs: st.Jobs, Folders: st.Folders, Projects: st.Projects, Mail: st.Mail,
	}, f.Mongo.ChangesetAutoCommit)

	hasAuth, hosts, err := wireAuth(f, db.URI, srv)
	if err != nil {
		return err
	}
	// Audit SEC-05 : posé avant le règlement d'un déploiement, la reprise
	// des orphelins et la relève (plus bas).
	for _, line := range applyDeployHold(tw.Manager, hasAuth, home, f.Tickets.Autopilot, f.Tickets.AutoPush) {
		log.Printf("jarvisapp: %s", line)
	}
	// Consignes planifiées de l'assistant : construites après les comptes
	// (la portée d'un propriétaire en dépend), démarrées après le règlement
	// d'un déploiement en attente (plus bas).
	scheduler, err := wireSchedules(srv, f, db.URI, notifier)
	if err != nil {
		return err
	}
	// Supervision : la session de disponibilité s'ouvre avant l'écoute.
	attachInfra(lc, srv, infraDeps{F: f, Home: home, ModuleDir: dir, DB: db, Tickets: tw})
	log.Printf("jarvisapp: analyse de %s...", dir)
	if err := srv.Refresh(); err != nil {
		return err
	}

	staticContent, err := fs.Sub(staticFS, "static")
	if err != nil {
		return fmt.Errorf("static assets: %w", err)
	}
	mux := srv.Routes()
	mountStatic(mux, staticContent)

	log.Printf("jarvisapp: listening on http://%s (doc types: %v)", f.HTTP.Addr, registry.Names())
	log.Printf("jarvisapp: jobs -> mongodb %s/%s", f.Mongo.DB, f.Mongo.Jobs)
	if f.Docs.OutDir != "" {
		log.Printf("jarvisapp: copie locale des résultats -> %s", f.Docs.OutDir)
	}
	// Écouter d'abord : un déploiement en attente ne se confirme qu'une fois
	// la nouvelle version capable de répondre.
	ln, err := net.Listen("tcp", f.HTTP.Addr)
	if err != nil {
		return err
	}
	startAfterListen(lc, startDeps{F: f, ModuleDir: dir, Tickets: tw, Scheduler: scheduler})
	if !f.HTTP.TailnetOnly {
		log.Printf("jarvisapp: ATTENTION, ouvert à tout le réseau local (--tailnet-only=false)")
	}
	handler := srv.frontHandler(mux, hosts, f.HTTP.TailnetOnly)
	if err := lc.Serve(ln, handler); err != nil {
		return err
	}
	lc.Wait()
	log.Printf("jarvisapp: arrêt propre terminé")
	return nil
}
