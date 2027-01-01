package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/claudecode"
	"github.com/JulianAndrieux/Jarvis/internal/deploy"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/secaudit"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
	"github.com/JulianAndrieux/Jarvis/internal/visual"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
	"github.com/JulianAndrieux/Jarvis/internal/workspace"
)

// ticketDeps : ce dont le cycle des tickets a besoin.
type ticketDeps struct {
	F        *appFlags
	Dir      string // racine du module
	Home     string
	Store    tickets.Store
	Gate     *gate.Gate
	Agents   *agents.Registry
	Sandbox  sandboxSetup
	Limits   *usagelimit.Tracker
	Jobs     *webapp.JobManager
	Notifier *notify.Service
	Lc       *lifecycle
	// Executable : le binaire en service (os.Executable en production).
	Executable func() (string, error)
}

// ticketWiring : le gestionnaire des tickets et ce qui l'entoure.
type ticketWiring struct {
	Manager       *tickets.Manager
	Git           workspace.Manager // copies de travail et opérations git des tickets
	WorktreesRoot string            // "" sans --agent-dev
	SecAudit      *secaudit.Service
}

// wireTickets : analyse (jalons 26-27), développement (jalon 28), relecture
// (jalons 36, 38), déploiement (jalon 30), Claude Code (jalon 41) et agent
// sécurité. L'agent partage la file des documents : les modèles locaux ne
// sont jamais sollicités par les deux en même temps (cf. jalon 21 bis).
func wireTickets(d ticketDeps) (ticketWiring, error) {
	f, a, tk := d.F, d.F.Agent, d.F.Tickets
	var w ticketWiring
	if d.Executable == nil {
		d.Executable = os.Executable
	}
	claudeMD, _ := os.ReadFile(filepath.Join(d.Dir, "CLAUDE.md"))
	// Contexte donné aux agents des tickets : le début de CLAUDE.md et la
	// carte des paquets (où vit quoi). Le prompt système entier doit
	// laisser de la place à la conversation (--agent-context-chars).
	brief := agent.ProjectBrief(string(claudeMD), 2500)
	codeMap := agent.PackageMap(d.Dir, 3000)
	m := &tickets.Manager{
		Limits: d.Limits,
		Store:  d.Store,
		Gate:   d.Gate,
		Analyst: &agent.Analyzer{
			Model:           agent.HTTPModel{BaseURL: a.URL, Model: a.Model, HTTP: &http.Client{Timeout: a.Timeout}, MaxTokens: a.MaxTokens, Temperature: a.Temperature},
			Tools:           agent.Tools{Root: d.Dir},
			ProjectBrief:    brief,
			CodeMap:         codeMap,
			ContextChars:    a.ContextChars,
			ToolOutputChars: a.ToolOutputChars,
			DisableThinking: !a.Thinking,
			Instructions:    d.Agents.PromptFunc(agents.Analysis),
		},
	}
	w.Manager = m
	// Développement (jalon 28) : copie de travail git isolée par ticket,
	// vérification finale refaite par Jarvis.
	if a.Dev {
		w.WorktreesRoot = worktreesRoot(a.WorktreesDir, d.Home)
		checker := workspace.Checker{Timeout: 10 * time.Minute, Sandbox: d.Sandbox.SB, GoCache: d.Sandbox.GoCache}
		w.Git = workspace.Manager{Repo: d.Dir, Root: w.WorktreesRoot}
		m.Workspace = w.Git
		m.Verifier = checker
		m.Developer = &agent.Developer{
			Model:           agent.HTTPModel{BaseURL: a.URL, Model: a.Model, HTTP: &http.Client{Timeout: a.Timeout}, MaxTokens: a.MaxTokens, Temperature: a.Temperature},
			Checker:         checker,
			ProjectBrief:    brief,
			CodeMap:         codeMap,
			ContextChars:    a.ContextChars,
			ToolOutputChars: a.ToolOutputChars,
			DisableThinking: !a.Thinking,
			Instructions:    d.Agents.PromptFunc(agents.Development),
			Temperature:     a.Temperature,
		}
		if a.Review {
			// Même modèle, température 0 : un verdict stable.
			codeReviewer := &agent.Reviewer{
				Model:           agent.HTTPModel{BaseURL: a.URL, Model: a.Model, HTTP: &http.Client{Timeout: a.Timeout}, MaxTokens: a.MaxTokens},
				ProjectBrief:    brief,
				CodeMap:         codeMap,
				ContextChars:    a.ContextChars,
				ToolOutputChars: a.ToolOutputChars,
				DisableThinking: !a.Thinking,
				Instructions:    d.Agents.PromptFunc(agents.Review),
			}
			reviewers := tickets.MultiReviewer{codeReviewer}
			if _, err := os.Stat(a.ChromePath); a.VisualReview && err == nil {
				self, _ := d.Executable()
				reviewers = append(reviewers, &visual.Reviewer{
					Build:        deploy.GoBuild,
					Launch:       launchIsolated(f.Mongo.Jobs, f.Mongo.Tickets, d.Sandbox),
					BeforeBinary: self,
					Capturer:     visual.Chrome{Path: a.ChromePath},
					Judge:        visual.VisionJudge{BaseURL: a.URL, Model: a.Model, HTTP: &http.Client{Timeout: a.Timeout}},
				})
				log.Printf("jarvisapp: relecture visuelle activée (captures avant/après)")
			} else if a.VisualReview {
				log.Printf("jarvisapp: relecture visuelle désactivée : Chrome introuvable (%s)", a.ChromePath)
			}
			m.Reviewer = reviewers
			log.Printf("jarvisapp: relecture des diffs activée")
		}
		log.Printf("jarvisapp: développement des tickets activé (copies de travail : %s)", w.WorktreesRoot)
	}
	// Déploiement (jalon 30) : au diff accepté, fusion vérifiée dans main,
	// essai à blanc, puis remplacement du processus par la nouvelle version.
	if a.Dev && a.Deploy {
		binary, err := d.Executable()
		if err == nil {
			binary, err = filepath.EvalSymlinks(binary)
		}
		if err != nil {
			return w, fmt.Errorf("chemin du binaire en service : %w", err)
		}
		m.Deployer = deploy.Deployer{
			Git:        w.Git,
			Verifier:   m.Verifier,
			Binary:     binary,
			MarkerPath: a.DeployMarker,
			Smoke:      smokeTest(f.Mongo.Jobs, f.Mongo.Tickets, d.Sandbox),
			// Arrêt propre avant syscall.Exec (audit QUA-03).
			Restart: d.Lc.Restarter(deploy.Exec),
		}
		m.Busy = busyReason(d.Jobs, m)
		m.Pusher, m.AutoPush = w.Git, tk.AutoPush
		log.Printf("jarvisapp: déploiement des tickets activé (binaire %s)", binary)
	}
	log.Printf("jarvisapp: agent des tickets -> %s (%s)", a.URL, a.Model)
	// Claude Code (jalon 41) : mêmes étapes, même vérification par Jarvis,
	// mais le travail d'agent part à Claude plutôt qu'au modèle local.
	if bin, err := findClaude(tk.ClaudeBin); err == nil {
		cli := claudecode.CLI{Binary: bin, Model: tk.ClaudeModel, Timeout: tk.ClaudeTimeout, Limits: d.Limits, Sandbox: d.Sandbox.SB, GoCache: d.Sandbox.GoCache}
		snapshots := workspace.Manager{Repo: d.Dir, Root: worktreesRoot(a.WorktreesDir, d.Home)}
		set := &tickets.AgentSet{Analyst: claudecode.Analyst{Runner: cli, Snapshot: snapshots.Snapshot}}
		if m.Developer != nil {
			set.Developer = claudecode.Developer{Runner: cli}
			if m.Reviewer != nil {
				set.Reviewer = claudecode.Reviewer{Runner: cli}
			}
		}
		m.Claude = set
		m.DefaultAgent = tickets.AgentKind(tk.DefaultAgent)
		log.Printf("jarvisapp: Claude Code pour les tickets -> %s", bin)
		w.SecAudit = newSecurityAudit(securityAuditDeps{
			On: tk.SecurityAudit, Runner: cli, Repo: snapshots, Tickets: m, Limits: d.Limits,
			Notifier: d.Notifier, StatePath: tk.SecurityAuditState, Interval: tk.SecurityAuditInterval,
			MaxAge: tk.SecurityAuditMaxAge, MaxTickets: tk.SecurityAuditMaxTickets, Log: log.Printf,
		})
	} else {
		log.Printf("jarvisapp: Claude Code introuvable (%v) : tickets au modèle local seulement", err)
	}
	m.Autopilot = tk.Autopilot
	m.AutoRetry = tk.AutoRetry
	m.RetryDelay = tk.RetryDelay
	if line := autoRetryLine(tk.AutoRetry, tk.Pickup, tk.RetryDelay); line != "" {
		log.Printf("jarvisapp: %s", line)
	}
	return w, nil
}

// autoRetryLine : ce que le démarrage dit des relances automatiques.
func autoRetryLine(retry int, pickup, delay time.Duration) string {
	switch {
	case retry > 0 && pickup > 0:
		return fmt.Sprintf("relance automatique des tickets en échec : %d fois au plus, délai %s puis doublé", retry, delay)
	case retry > 0:
		return "relance automatique des tickets inactive : elle passe par la relève (--ticket-pickup=0)"
	}
	return ""
}

// findClaude : le CLI claude demandé, sinon sur le PATH, sinon là où
// son installateur le met (~/.local/bin) — lancé depuis le Dock, le PATH
// est minimal.
func findClaude(flagValue string) (string, error) {
	if flagValue != "" {
		return exec.LookPath(flagValue)
	}
	if bin, err := exec.LookPath("claude"); err == nil {
		return bin, nil
	}
	home, _ := os.UserHomeDir()
	return exec.LookPath(filepath.Join(home, ".local", "bin", "claude"))
}
