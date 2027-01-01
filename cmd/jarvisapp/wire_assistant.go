package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/claudecode"
	"github.com/JulianAndrieux/Jarvis/internal/filegen"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/models"
	"github.com/JulianAndrieux/Jarvis/internal/notes"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/projects"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// assistantModels : les modèles proposés pour l'assistant (jalon 55,
// ticket « Assistant avec d'autres modèles »). Claude, sans aucun outil
// intégré, avec les seuls outils de Jarvis — servis sur une adresse locale à
// part (Hub MCP, ouvert pour Claude seulement), derrière un jeton valable le
// temps d'une réponse. Ou un modèle local : les outils sont appelés en
// mémoire, rien ne sort de la machine. claudeDesc est vide sans Claude.
func assistantModels(lc *lifecycle, f *appFlags, limits *usagelimit.Tracker, sb sandboxSetup, g *gate.Gate, profiles map[string][]models.Server) ([]assistant.ModelOption, string, error) {
	if !f.Assistant.On {
		return nil, "", nil
	}
	var claudeRunner assistant.Runner
	var claudeDesc string
	if bin, err := findClaude(f.Tickets.ClaudeBin); err != nil {
		log.Printf("jarvisapp: assistant : Claude Code introuvable (%v)", err)
	} else {
		hub := mcp.NewHub()
		toolsURL, err := hub.Listen(lc.Context())
		if err != nil {
			return nil, "", fmt.Errorf("assistant : %w", err)
		}
		claudeRunner = claudecode.Assistant{Runner: claudecode.CLI{Binary: bin, Model: f.Tickets.ClaudeModel, Timeout: f.Assistant.Timeout, Limits: limits, Sandbox: sb.SB}, Hub: hub, URL: toolsURL}
		claudeDesc = fmt.Sprintf("Claude Code %s, outils sur %s", bin, toolsURL)
	}
	a := f.Agent
	return assistantModelOptions(assistantModelConfig{
		Claude: claudeRunner, Web: f.Assistant.Web, Local: f.Assistant.Local,
		LLMURL: f.Models.LLMURL, LLMModel: f.Models.LLMModel, AgentURL: a.URL, AgentModel: a.Model,
		AgentContextChars: a.ContextChars, AgentToolOutputChars: a.ToolOutputChars, AgentMaxTokens: a.MaxTokens,
		AgentThinking: a.Thinking, Gate: g, Profiles: profiles,
		GateWait: f.Assistant.LocalWait, HTTPTimeout: f.Assistant.Timeout,
	}), claudeDesc, nil
}

// assistantStores : conversations, réglages, préférences.
type assistantStores struct {
	Conversations assistant.Store
	Settings      assistant.SettingsStore
	Preferences   assistant.PreferenceStore
}

// openAssistantStores ouvre les stores de l'assistant (demande une vraie
// base).
func openAssistantStores(f *appFlags, uri string) (assistantStores, error) {
	var st assistantStores
	db := f.Mongo
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	conv, err := assistant.NewMongoStore(ctx, uri, db.DB, db.Assistant)
	cancel()
	if err != nil {
		return st, fmt.Errorf("assistant : %w", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	set, err := assistant.NewMongoSettingsStore(ctx, uri, db.DB, db.AssistantSettings)
	cancel()
	if err != nil {
		return st, fmt.Errorf("assistant : réglages : %w", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	pref, err := assistant.NewMongoPreferenceStore(ctx, uri, db.DB, db.AssistantPreferences)
	cancel()
	if err != nil {
		return st, fmt.Errorf("assistant : préférences : %w", err)
	}
	return assistantStores{Conversations: conv, Settings: set, Preferences: pref}, nil
}

// assistantDeps : ce dont le service de l'assistant a besoin.
type assistantDeps struct {
	Stores       assistantStores
	Models       []assistant.ModelOption
	DefaultModel string
	Timeout      time.Duration
	Limits       *usagelimit.Tracker
	Notes        *notes.Service
	Mail         *mail.Service
	Jobs         *webapp.JobManager
	Calendar     *calendar.Service
	Projects     *projects.Service
	Agents       *agents.Registry
	Validation   bool // un changeset existe : les actions peuvent attendre
	Sandbox      sandboxSetup
	Notifier     *notify.Service
	Hooks        *jobFinishHooks
}

// newAssistantService assemble l'assistant et l'abonne à la fin des
// traitements (relance d'une conversation dont un fichier joint est prêt).
func newAssistantService(d assistantDeps) *assistant.Service {
	svc := &assistant.Service{
		Store:        d.Stores.Conversations,
		Limits:       d.Limits,
		Models:       d.Models,
		DefaultModel: d.DefaultModel,
		// Fichiers créés par l'assistant : leur propre instance
		// LibreOffice (un grand tableur ne fait pas attendre les imports).
		Tools: assistantToolbox(d.Notes, d.Mail, d.Jobs, d.Calendar, &filegen.Maker{
			Exporter: &formats.LocalConverter{ProfileDir: filepath.Join(os.TempDir(), "jarvis-libreoffice-files"), Sandbox: d.Sandbox.SB},
		}),
		Instructions: d.Agents.PromptFunc(agents.Assistant),
		Timeout:      d.Timeout,
		Log:          log.Printf,
		DefaultScope: tenancy.LocalScope(),
		// Réglage « me faire valider ses actions » : possible seulement si
		// les actions peuvent attendre dans un changeset.
		Settings:   d.Stores.Settings,
		Validation: d.Validation,
		// Fichiers joints : relire un document, relancer la
		// conversation quand son traitement est fini.
		Documents: d.Jobs,
		// Projets : consignes du projet et recherches limitées.
		Projects: d.Projects,
		// Préférences : proposées par l'outil propose_preference,
		// ajoutées aux consignes une fois retenues par l'utilisateur.
		Preferences: d.Stores.Preferences,
	}
	svc.Tools.Preferences = d.Stores.Preferences
	if d.Notifier != nil {
		svc.OnReply = assistantNotifier(d.Notifier)
	}
	if d.Hooks != nil {
		d.Hooks.Add(svc.DocumentFinished)
	}
	return svc
}

// assistantStartupLines : ce que le démarrage dit de l'assistant.
func assistantStartupLines(opts []assistant.ModelOption, defaultModel, claudeDesc string, web bool) []string {
	labels := make([]string, 0, len(opts))
	for _, o := range opts {
		labels = append(labels, o.Label)
	}
	lines := []string{fmt.Sprintf("assistant activé (modèles proposés : %s ; par défaut %s)", strings.Join(labels, ", "), defaultModel)}
	if claudeDesc != "" {
		lines = append(lines, "assistant : "+claudeDesc)
		w := "non"
		if web {
			w = "oui"
		}
		lines = append(lines, "assistant : web sur autorisation par question : "+w)
	}
	return lines
}

// openScheduleStore : les consignes planifiées (demande une vraie base).
func openScheduleStore(f *appFlags, uri string) (*assistant.MongoScheduleStore, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := assistant.NewMongoScheduleStore(ctx, uri, f.Mongo.DB, f.Mongo.AssistantSchedules)
	if err != nil {
		return nil, fmt.Errorf("consignes planifiées : %w", err)
	}
	return s, nil
}

// newScheduler : les consignes planifiées de l'assistant, exécutées avec la
// portée de leur propriétaire.
func newScheduler(svc *assistant.Service, st assistant.ScheduleStore, dir assistant.ScheduleDirectory, acc *accounts.Manager, n *notify.Service) *assistant.Scheduler {
	s := &assistant.Scheduler{
		Service: svc, Store: st, Directory: dir,
		Location: time.Local, ScopeFor: scheduleScopeFor(acc),
		Log: log.Printf, DefaultScope: tenancy.LocalScope(),
	}
	if n != nil {
		s.OnRun = scheduleNotifier(n)
	}
	return s
}

// assistantWiring : ce que l'assistant reçoit du reste du démarrage.
type assistantWiring struct {
	Limits     *usagelimit.Tracker
	Sandbox    sandboxSetup
	Gate       *gate.Gate
	Profiles   map[string][]models.Server
	Jobs       *webapp.JobManager
	Mail       *mail.Service
	Calendar   *calendar.Service
	Agents     *agents.Registry
	Validation bool
	Notifier   *notify.Service
	Hooks      *jobFinishHooks
}

// wireAssistant pose l'assistant sur le serveur (srv.Assistant reste nil
// s'il est désactivé ou sans modèle).
func wireAssistant(lc *lifecycle, srv *Server, f *appFlags, uri string, w assistantWiring) error {
	opts, claudeDesc, err := assistantModels(lc, f, w.Limits, w.Sandbox, w.Gate, w.Profiles)
	if err != nil {
		return err
	}
	switch {
	case !f.Assistant.On:
		log.Printf("jarvisapp: assistant désactivé (--assistant=false)")
		return nil
	case len(opts) == 0:
		log.Printf("jarvisapp: assistant désactivé : aucun modèle (Claude Code introuvable, modèles locaux coupés)")
		return nil
	}
	st, err := openAssistantStores(f, uri)
	if err != nil {
		return err
	}
	srv.Assistant = newAssistantService(assistantDeps{
		Stores: st, Models: opts, DefaultModel: f.Assistant.DefaultModel, Timeout: f.Assistant.Timeout,
		Limits: w.Limits, Notes: srv.Notes, Mail: w.Mail, Jobs: w.Jobs, Calendar: w.Calendar,
		Projects: srv.Projects, Agents: w.Agents, Validation: w.Validation, Sandbox: w.Sandbox,
		Notifier: w.Notifier, Hooks: w.Hooks,
	})
	for _, line := range assistantStartupLines(opts, f.Assistant.DefaultModel, claudeDesc, f.Assistant.Web) {
		log.Printf("jarvisapp: %s", line)
	}
	return nil
}

// wireSchedules : les consignes planifiées, nil si l'assistant ou elles sont
// désactivés.
func wireSchedules(srv *Server, f *appFlags, uri string, n *notify.Service) (*assistant.Scheduler, error) {
	switch {
	case srv.Assistant == nil:
		return nil, nil // assistant désactivé : rien à planifier (déjà dit plus haut)
	case !f.Assistant.Schedules:
		log.Printf("jarvisapp: consignes planifiées désactivées (--assistant-schedules=false)")
		return nil, nil
	}
	st, err := openScheduleStore(f, uri)
	if err != nil {
		return nil, err
	}
	s := newScheduler(srv.Assistant, st, st.Directory(), srv.Accounts, n)
	srv.Schedules = s
	return s, nil
}

// assistantToolbox : les outils de l'assistant. Un agenda absent (nil) ne
// doit pas devenir une interface non nil : read_calendar serait offert sans
// agenda.
func assistantToolbox(n *notes.Service, m *mail.Service, jobs *webapp.JobManager, cal *calendar.Service, files *filegen.Maker) *assistant.Toolbox {
	box := &assistant.Toolbox{Notes: n, Mail: m, Jobs: jobs}
	if cal != nil {
		box.Calendar = cal
	}
	// create_file range le fichier dans Documents : sans documents, pas
	// d'outil.
	if files != nil && jobs != nil {
		box.Files = files
	}
	return box
}
