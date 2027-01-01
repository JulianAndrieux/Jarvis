// Package claudecode fait travailler Claude Code (le CLI `claude`, sans
// interface) sur les tickets de Jarvis (jalon 41) : analyse, développement
// et relecture, à la place du modèle local quand le ticket le demande.
// Chaque action de Claude (fichier lu, commande lancée) rejoint le fil du
// ticket, comme pour l'agent local.
package claudecode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
	"github.com/JulianAndrieux/Jarvis/internal/sandbox"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Request : une session de Claude Code.
type Request struct {
	// Dir : le dossier de travail (le dépôt, ou la copie de travail du
	// ticket) — Claude y lit son CLAUDE.md.
	Dir    string
	Prompt string
	// System : consignes ajoutées au prompt système de Claude Code.
	System string
	// Tools : les seuls outils autorisés sans demander (un outil absent est
	// refusé : personne ne répond aux demandes en mode non interactif).
	Tools []string
	// Edit : modifications de fichiers acceptées (dans Dir) et, pour les
	// commandes Go, GOPROXY=off/GOFLAGS=-mod=readonly (développement, SEC-03).
	Edit bool
	// Schema : la réponse finale suit ce schéma JSON (Result.Structured).
	Schema json.RawMessage
	// SystemPrompt remplace le prompt système de Claude Code (au lieu de
	// s'y ajouter comme System) — pour un agent qui n'est pas un
	// développeur (l'assistant, jalon 55).
	SystemPrompt string
	// NoBuiltins retire tous les outils intégrés (fichiers, terminal,
	// web) : ne restent que ceux des serveurs de MCPConfig.
	NoBuiltins bool
	// BuiltinTools : avec NoBuiltins, les seuls outils intégrés gardés
	// (l'assistant avec le web autorisé : WebSearch, WebFetch). Vide :
	// aucun.
	BuiltinTools []string
	// MCPConfig : fichier de configuration des serveurs d'outils offerts
	// à cette session ("" : aucun).
	MCPConfig string
	// Sandboxed : la session est enfermée dans le bac à sable du CLI (les
	// agents des tickets, SEC-17 — pas l'assistant, sans outil intégré).
	Sandboxed bool
}

// Result : la fin d'une session.
type Result struct {
	Text       string
	Structured json.RawMessage
	CostUSD    float64
	Turns      int
}

// Runner lance une session — CLI en production, une fake dans les tests.
type Runner interface {
	Run(ctx context.Context, req Request, onStep func(tickets.AgentStep)) (Result, error)
}

// CLI lance le binaire `claude` en mode non interactif.
type CLI struct {
	Binary string // "" : claude, cherché sur le PATH
	Model  string // "" : le modèle par défaut de Claude Code
	// Timeout : durée maximale d'une session (0 : 1 h).
	Timeout time.Duration
	// Now : l'horloge (nil : time.Now) — pour l'heure de remise à zéro.
	Now func() time.Time
	// Limits, si non-nil, note la pause quand Claude atteint sa limite
	// d'usage (barre latérale, page Assistant, relève des tickets).
	Limits *usagelimit.Tracker
	// Sandbox, si non nil, enferme les sessions marquées Sandboxed
	// (SEC-17) : ~/.jarvis et les autres secrets masqués, dont
	// le dossier de configuration de Claude de l'hôte (~/.claude,
	// $CLAUDE_CONFIG_DIR, ~/.claude.json), remplacé par un CLAUDE_CONFIG_DIR
	// jetable (copie des identifiants et de l'état ; seul le jeton OAuth
	// renouvelé revient sur l'hôte, validé) ; seuls le dossier de travail
	// (en développement), ce dossier jetable, l'état et le cache de Claude
	// et GoCache en écriture ; ses binaires en lecture seule ; réseau
	// partagé (l'API d'Anthropic).
	Sandbox *sandbox.Sandbox
	// GoCache : cache de compilation dédié aux sessions de développement
	// enfermées ("" : celui de l'utilisateur).
	GoCache string
}

// claudeWritable : ce que Claude Code doit pouvoir écrire dans HOME en plus
// de son dossier de configuration (état de session, caches) — gardé en
// écriture dans le bac à sable. Ni ~/.local/share/claude (ses binaires), ni
// ~/.claude, $CLAUDE_CONFIG_DIR ou ~/.claude.json : Claude les lit ou les
// exécute ensuite hors du bac à sable ; ils sont masqués, et la session a
// son propre dossier jetable (newSessionConfig ; tickets « Sécu
// sandbox-claude-dirs-ecriture-persistance » et « Sécu
// sandbox-claude-config-liste-noire-incomp »).
var claudeWritable = []string{".local/state/claude", ".cache/claude"}

// sandboxSetup : la politique d'une session enfermée, son dossier de
// configuration jetable, et ce qu'il faut faire après la session (recopie
// du jeton renouvelé, suppression du dossier ; jamais nil).
type sandboxSetup struct {
	Policy    sandbox.Policy
	ConfigDir string
	Finish    func(context.Context)
}

// sandboxPolicy : la politique d'une session enfermée. En cas d'erreur, le
// dossier jetable est déjà supprimé.
func (c CLI) sandboxPolicy(req Request) (sandboxSetup, error) {
	home, _ := os.UserHomeDir()
	cfg, err := newSessionConfig(home)
	if err != nil {
		return sandboxSetup{}, err
	}
	fail := func(err error) (sandboxSetup, error) {
		os.RemoveAll(cfg.Dir) // sans recopie : la session n'a pas tourné
		return sandboxSetup{}, err
	}
	var writable []string
	for _, d := range claudeWritable {
		p := filepath.Join(home, d)
		if _, err := os.Stat(p); err == nil {
			writable = append(writable, p)
		}
	}
	writable = append(writable, cfg.Dir)
	// Le dossier de configuration de l'hôte masqué (DefaultHidden :
	// ~/.claude, ~/.claude.json), $CLAUDE_CONFIG_DIR aussi.
	p := sandbox.Policy{Network: sandbox.Shared, Hide: sandbox.DefaultHidden(home)}
	if env := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(env) {
		p.Hide = append(p.Hide, env)
	}
	dir, err := filepath.Abs(req.Dir)
	if err != nil {
		return fail(err)
	}
	p.Chdir = dir
	if req.Edit {
		writable = append(writable, dir)
		// Le .git de la copie en lecture seule : Jarvis lance git dessus
		// hors du bac à sable (ticket « Sécu sandbox-evasion-gitdir-worktree »).
		g := filepath.Join(dir, ".git")
		if _, err := os.Lstat(g); err == nil {
			p.Protect = append(p.Protect, g)
		}
		// <copie>/.claude aussi : Claude piégé ou un `go test` n'y dépose
		// aucun réglage de projet (ticket « Sécu sandbox-claude-project-
		// settings-copie »).
		cd, err := ensureProtectedDir(dir)
		if err != nil {
			return fail(err)
		}
		p.Protect = append(p.Protect, cd)
		if c.GoCache != "" {
			if err := os.MkdirAll(c.GoCache, 0o700); err != nil {
				return fail(err)
			}
			writable = append(writable, c.GoCache)
		}
	} else {
		p.ReadOnly = []string{dir}
	}
	p.Writable = writable
	return sandboxSetup{Policy: p, ConfigDir: cfg.Dir, Finish: cfg.Finish}, nil
}

func (c CLI) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// limited : une limite d'usage reconnue est rendue typée et notée.
func (c CLI) limited(err error, stderr string) error {
	err = limitError(err, stderr, c.now())
	if le, ok := usagelimit.As(err); ok {
		c.Limits.Pause(usagelimit.ResumeAt(le, c.now()))
	}
	return err
}

func (c CLI) args(req Request) []string {
	mode := "default"
	if req.Edit {
		mode = "acceptEdits"
	}
	// La demande (req.Prompt) n'est jamais un argument : elle passe par
	// l'entrée standard (Run). Un argument est limité à 128 Kio sous Linux
	// — la relecture d'un gros diff échouait (« argument list too long ») —
	// et se lit dans la liste des processus.
	args := []string{"-p"}
	args = append(args,
		"--output-format", "stream-json", "--verbose",
		"--no-session-persistence",
		// Les serveurs MCP de l'utilisateur (Gmail, Drive…) n'ont rien à
		// faire dans un ticket.
		"--strict-mcp-config",
		// Un hook est une commande shell : Jarvis n'en veut aucun, même si
		// un réglage de l'utilisateur avait été piégé (ticket « Sécu
		// sandbox-claude-dirs-ecriture-persistance »).
		"--settings", `{"disableAllHooks":true}`,
		// Seuls les réglages utilisateur (le CLAUDE_CONFIG_DIR jetable dans
		// le bac à sable) : ceux de projet et locaux du dossier, qu'un
		// ticket peut écrire, ne sont jamais chargés (ticket « Sécu
		// sandbox-claude-project-settings-copie »). Ne jamais y ajouter
		// project ni local.
		"--setting-sources", "user",
		"--permission-mode", mode,
		"--allowedTools", strings.Join(req.Tools, ","),
	)
	if req.NoBuiltins {
		args = append(args, "--tools", strings.Join(req.BuiltinTools, ","))
	}
	if req.MCPConfig != "" {
		args = append(args, "--mcp-config", req.MCPConfig)
	}
	if req.SystemPrompt != "" {
		args = append(args, "--system-prompt", req.SystemPrompt)
	}
	if req.System != "" {
		args = append(args, "--append-system-prompt", req.System)
	}
	if len(req.Schema) > 0 {
		args = append(args, "--json-schema", string(req.Schema))
	}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	return args
}

// Run lance la session et suit son flux jusqu'au résultat.
func (c CLI) Run(ctx context.Context, req Request, onStep func(tickets.AgentStep)) (Result, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bin := c.Binary
	if bin == "" {
		bin = "claude"
	}
	// SEC-10 : son propre groupe de processus, tué au délai et après la
	// session — un `go test` ou un serveur lancé par le Bash de Claude ne
	// lui survit pas.
	// Aucune session sur un dossier qui porte des réglages de projet de
	// Claude Code, bac à sable ou non (ticket « Sécu sandbox-claude-
	// project-settings-copie »).
	if req.Dir != "" {
		if err := refuseProjectSettings(req.Dir); err != nil {
			return Result{}, fmt.Errorf("claude code : %w", err)
		}
	}
	cmd := safecmd.Command(ctx, bin, c.args(req)...)
	cmd.Dir = req.Dir
	// SEC-03 : environnement sur liste blanche. Le CLI et tout ce qu'il
	// lance (dont `go test` sur du code qu'il vient d'écrire) en héritent :
	// ni URI MongoDB ni autre secret de jarvisapp.
	cmd.Env = sessionEnv(os.Environ(), req.Edit)
	if req.Sandboxed && c.Sandbox.Enabled() {
		setup, err := c.sandboxPolicy(req)
		if err != nil {
			return Result{}, fmt.Errorf("claude code : bac à sable : %w", err)
		}
		// Avant le defer de safecmd.Reap : exécuté après lui, une fois la
		// session terminée.
		defer setup.Finish(ctx)
		cmd.Env = setEnv(cmd.Env, "CLAUDE_CONFIG_DIR", setup.ConfigDir)
		// Les binaires de Claude sont en lecture seule dans le bac à sable.
		cmd.Env = append(cmd.Env, "DISABLE_AUTOUPDATER=1")
		if req.Edit {
			cmd.Env = sandboxGoEnv(cmd.Env, c.GoCache)
		}
		if err := c.Sandbox.Wrap(cmd, setup.Policy); err != nil {
			return Result{}, fmt.Errorf("claude code : bac à sable : %w", err)
		}
	}
	cmd.Stdin = strings.NewReader(req.Prompt)
	stderr := &safecmd.TailBuffer{} // borné : la fin, là où est l'erreur
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("claude code : %w", err)
	}
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("claude code : lancement impossible (%s) : %w", bin, err)
	}
	defer safecmd.Reap(cmd)
	res, perr := parse(stdout, req.Dir, onStep)
	io.Copy(io.Discard, stdout)
	werr := cmd.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		return Result{}, fmt.Errorf("claude code : session arrêtée après %s", timeout)
	}
	if perr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			perr = fmt.Errorf("%w — %s", perr, clipTail(msg, 2000))
		}
		return Result{}, c.limited(perr, stderr.String())
	}
	if werr != nil {
		return Result{}, c.limited(fmt.Errorf("claude code : %w — %s", werr, clipTail(strings.TrimSpace(stderr.String()), 2000)), stderr.String())
	}
	return res, nil
}

// event : une ligne du flux stream-json (seuls les champs utiles).
type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	// Message : un objet ({content}) pour assistant/user, un texte pour
	// un refus de permission.
	Message    json.RawMessage `json:"message"`
	ToolName   string          `json:"tool_name"`
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	Structured json.RawMessage `json:"structured_output"`
	Cost       float64         `json:"total_cost_usd"`
	Turns      int             `json:"num_turns"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// parse suit le flux : un texte de Claude devient une étape, un appel
// d'outil aussi, une fois son résultat connu (en détail).
func parse(r io.Reader, dir string, onStep func(tickets.AgentStep)) (Result, error) {
	br := bufio.NewReader(r)
	pending := map[string]string{} // appel d'outil -> son résumé
	lastText := ""                 // le dernier texte de Claude
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var e event
			if jerr := json.Unmarshal(line, &e); jerr != nil {
				return Result{}, fmt.Errorf("claude code : sortie inattendue : %s", clip(strings.TrimSpace(string(line)), 500))
			}
			switch e.Type {
			case "system":
				if e.Subtype == "permission_denied" {
					var msg string
					json.Unmarshal(e.Message, &msg)
					onStep(tickets.AgentStep{Summary: "⚠ Refusé : " + e.ToolName, Detail: msg})
				}
			case "assistant", "user":
				var msg struct {
					Content json.RawMessage `json:"content"`
				}
				json.Unmarshal(e.Message, &msg)
				var blocks []block
				json.Unmarshal(msg.Content, &blocks) // un texte seul : rien à suivre
				for _, b := range blocks {
					switch b.Type {
					case "text":
						if text := strings.TrimSpace(b.Text); text != "" {
							lastText = text
							first, _, _ := strings.Cut(text, "\n")
							onStep(tickets.AgentStep{Summary: "Claude : " + clip(first, 200), Detail: text})
						}
					case "tool_use":
						if b.Name != "StructuredOutput" {
							pending[b.ID] = toolSummary(b.Name, b.Input, dir)
						}
					case "tool_result":
						summary, ok := pending[b.ToolUseID]
						if !ok {
							continue
						}
						delete(pending, b.ToolUseID)
						if b.IsError {
							summary = "⚠ " + summary
						}
						onStep(tickets.AgentStep{Summary: summary, Detail: resultText(b.Content)})
					}
				}
			case "result":
				if e.IsError || e.Subtype != "success" {
					msg := e.Result
					if strings.TrimSpace(msg) == "" {
						msg = lastText
					}
					return Result{}, fmt.Errorf("claude code : session en échec (%s) %s", e.Subtype, clip(msg, 1000))
				}
				return Result{Text: e.Result, Structured: e.Structured, CostUSD: e.Cost, Turns: e.Turns}, nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return Result{}, errors.New("claude code : session terminée sans résultat")
			}
			return Result{}, fmt.Errorf("claude code : lecture : %w", err)
		}
	}
}

// toolSummary : l'appel d'outil en une ligne (chemins relatifs à dir).
func toolSummary(name string, input json.RawMessage, dir string) string {
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		Command  string `json:"command"`
		URL      string `json:"url"`   // WebFetch
		Query    string `json:"query"` // WebSearch
	}
	json.Unmarshal(input, &in)
	// Claude peut écrire le chemin résolu du dossier (macOS : /var ->
	// /private/var) : relatif à l'un ou à l'autre.
	roots := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		roots = append(roots, resolved)
	}
	rel := func(p string) string {
		for _, root := range roots {
			if r, err := filepath.Rel(root, p); err == nil && !strings.HasPrefix(r, "..") {
				return r
			}
		}
		return p
	}
	switch {
	case in.URL != "":
		return name + " " + clip(in.URL, 300)
	case in.Query != "":
		return name + " « " + clip(in.Query, 300) + " »"
	case in.Command != "":
		first, _, _ := strings.Cut(strings.TrimSpace(in.Command), "\n")
		return name + " : " + clip(first, 200)
	case in.FilePath != "":
		return name + " " + rel(in.FilePath)
	case in.Pattern != "":
		s := name + " " + in.Pattern
		if in.Path != "" {
			s += " dans " + rel(in.Path)
		}
		return s
	}
	return name
}

// resultText : le contenu d'un résultat d'outil (texte, ou liste de blocs).
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []block
	json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// clipTail garde les max derniers caractères (la fin d'une sortie
// d'erreur, là où est la cause).
func clipTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return "…" + string(r[len(r)-max:])
}

func clip(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
