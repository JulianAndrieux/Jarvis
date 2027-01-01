package main

import (
	"context"
	"log"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/calendar"
	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/llm"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
)

// mailDeps : ce dont le service des emails a besoin.
type mailDeps struct {
	Flags    mailFlags
	WorkDir  string
	LLMModel string
	Key      secretbox.Key
	Store    mail.Store
	Stager   *changes.Stager
	LLM      llm.HTTPClient
	Agents   *agents.Registry
	Gate     *gate.Gate
	Sandbox  sandboxSetup
}

// envFairAcquire : la file équitable des modèles (profil documents), dans
// l'environnement de la portée — le tri des emails appartient à un
// environnement, comme les documents.
func envFairAcquire(g *gate.Gate) func(ctx context.Context) (func(), error) {
	return func(ctx context.Context) (func(), error) {
		scope, _ := tenancy.FromContext(ctx)
		env := scope.Env
		if env == "" {
			env = tenancy.Local
		}
		return g.AcquireFair(ctx, gate.Documents, env)
	}
}

// newMailService : relève périodique, tri par le LLM des documents dans la
// file des modèles (profil documents).
func newMailService(d mailDeps) *mail.Service {
	return &mail.Service{
		Key:   d.Key,
		Store: d.Store,
		// Archivage et « payé » faits par l'assistant en mode validation :
		// mis en attente (SEC-12). nil sans changeset.
		Stager: d.Stager,
		Syncer: &mail.Syncer{Store: d.Store, Connect: mail.ConnectIMAP, Days: d.Flags.Days},
		// Brouillons de réponse : connexion à part de la relève (qui reste
		// en EXAMINE), APPEND dans le dossier \Drafts ; jamais d'envoi.
		ConnectDrafts: mail.ConnectDrafts,
		Triager:       &mail.Triager{LLM: d.LLM, Model: d.LLMModel, Prompt: d.Agents.PromptFunc(agents.MailTriage)},
		// Paiements : après le tri, même LLM et même file ; texte des PDF
		// joints par pdftotext (couche texte seulement, jamais le VLM).
		Payments: &mail.PaymentAnalyzer{
			LLM: d.LLM, Model: d.LLMModel, Prompt: d.Agents.PromptFunc(agents.MailPayment),
			PDFText: triage.PdftotextExtractor{Sandbox: d.Sandbox.SB}, WorkDir: d.WorkDir,
		},
		Acquire:    envFairAcquire(d.Gate),
		ConfigPath: d.Flags.Config,
		Interval:   d.Flags.Interval,
		Log:        log.Printf,
	}
}

// newCalendarService : agendas ICS téléchargés (GET https) et gardés en
// mémoire seulement ; nil sans configuration.
func newCalendarService(m mailFlags, key secretbox.Key) *calendar.Service {
	if m.CalendarConfig == "" {
		return nil
	}
	return &calendar.Service{ConfigPath: m.CalendarConfig, Key: key, Interval: m.CalendarInterval, Log: log.Printf}
}
