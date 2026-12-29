// Package assistantlocal fait répondre l'assistant (internal/assistant) par
// un modèle local servi par llama.cpp (ticket « Assistant avec d'autres
// modèles ») : la boucle d'appels d'outils tourne en Go, les outils de
// Jarvis sont appelés en mémoire — ni serveur MCP, ni CLI de Claude, rien
// ne sort de la machine.
//
// L'inférence locale est une ressource partagée et sérialisée (CLAUDE.md) :
// une réponse tient la file des modèles du début à la fin, pour qu'aucune
// bascule de profil ne tombe au milieu.
package assistantlocal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Valeurs par défaut, taillées pour Qwen3-8B à 8192 jetons de contexte.
const (
	DefaultGateWait        = 5 * time.Minute
	DefaultMaxSteps        = 12
	DefaultContextChars    = 14000
	DefaultToolOutputChars = 3000
	// deferDelay : quand réessayer une réponse planifiée dont la file était
	// occupée.
	deferDelay = 15 * time.Minute
)

// Runner implémente assistant.Runner avec un modèle local.
type Runner struct {
	Model agent.Model
	// Gate : la file des modèles (nil : aucune). Profile : le profil à
	// charger (gate.Documents, gate.Code ; vide : pas de bascule).
	Gate    *gate.Gate
	Profile string
	// GateWait : attente maximale de la file (0 : DefaultGateWait) ; au-delà,
	// la réponse est reportée (*assistant.DeferredError).
	GateWait time.Duration
	// MaxSteps borne les tours avec outils (0 : DefaultMaxSteps) ;
	// ContextChars la conversation envoyée ; ToolOutputChars une sortie
	// d'outil.
	MaxSteps        int
	ContextChars    int
	ToolOutputChars int
	// DisableThinking : /no_think ajouté aux consignes (Qwen3).
	DisableThinking bool
	Now             func() time.Time
}

func orDefault[T int | time.Duration](v, def T) T {
	if v > 0 {
		return v
	}
	return def
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Run fait répondre le modèle, en exécutant les outils qu'il appelle avec
// le contexte reçu (qui porte la portée et l'origine posées par
// assistant.Service).
func (r Runner) Run(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
	if r.Model == nil {
		return assistant.Reply{}, errors.New("assistant local : aucun modèle")
	}
	if err := ctx.Err(); err != nil {
		return assistant.Reply{}, err
	}
	if r.Gate != nil {
		release, err := r.acquire(ctx)
		if err != nil {
			return assistant.Reply{}, err
		}
		defer release()
	}

	system := req.System
	if r.DisableThinking {
		system += "\n\n/no_think"
	}
	msgs := []agent.Message{{Role: "system", Content: system}, {Role: "user", Content: req.Prompt}}
	specs := toolSpecs(req.Tools)
	byName := map[string]mcp.Tool{}
	for _, t := range req.Tools {
		byName[t.Name] = t
	}
	turns := 0
	for step := 0; step < orDefault(r.MaxSteps, DefaultMaxSteps); step++ {
		out, err := r.chat(ctx, msgs, specs)
		turns++
		if err != nil {
			return assistant.Reply{}, err
		}
		if len(out.ToolCalls) == 0 {
			return r.final(out, turns)
		}
		msgs = append(msgs, r.runTools(ctx, out, byName)...)
	}
	msgs = append(msgs, agent.Message{Role: "user", Content: "Limite d'étapes atteinte : réponds maintenant avec ce que tu as, sans appeler d'outil."})
	out, err := r.chat(ctx, msgs, nil)
	turns++
	if err != nil {
		return assistant.Reply{}, err
	}
	return r.final(out, turns)
}

// acquire prend la file des modèles ; une attente trop longue (le contexte
// de la réponse restant valide) est un report, pas un échec.
func (r Runner) acquire(ctx context.Context) (func(), error) {
	env := tenancy.EnvID("")
	if scope, ok := tenancy.FromContext(ctx); ok {
		env = scope.Env
	}
	wctx, cancel := context.WithTimeout(ctx, orDefault(r.GateWait, DefaultGateWait))
	defer cancel()
	release, err := r.Gate.AcquireFair(wctx, r.Profile, env)
	if err == nil {
		return release, nil
	}
	if ctx.Err() == nil && errors.Is(wctx.Err(), context.DeadlineExceeded) {
		return nil, &assistant.DeferredError{Until: r.now().Add(deferDelay), Reason: "modèles locaux occupés (un autre traitement tient la file) — réessaie plus tard"}
	}
	return nil, err
}

func (r Runner) chat(ctx context.Context, msgs []agent.Message, specs []agent.ToolSpec) (agent.Message, error) {
	out, err := r.Model.Chat(ctx, compact(msgs, orDefault(r.ContextChars, DefaultContextChars)), specs)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return agent.Message{}, fmt.Errorf("assistant local : %w", cerr)
		}
		return agent.Message{}, fmt.Errorf("assistant local : %w", err)
	}
	return out, nil
}

var thinkRE = regexp.MustCompile(`(?s)<think>.*?</think>`)

func (r Runner) final(out agent.Message, turns int) (assistant.Reply, error) {
	text := strings.TrimSpace(thinkRE.ReplaceAllString(out.Content, ""))
	if text == "" {
		return assistant.Reply{}, errors.New("assistant local : le modèle n'a rien répondu")
	}
	return assistant.Reply{Text: text, Turns: turns}, nil
}

// runTools exécute les appels d'un tour : rend le message de l'assistant
// (arguments invalides remplacés par {} — llama.cpp répond 500 en relisant
// un historique qui en contient) suivi d'un message "tool" par appel.
func (r Runner) runTools(ctx context.Context, out agent.Message, tools map[string]mcp.Tool) []agent.Message {
	limit := orDefault(r.ToolOutputChars, DefaultToolOutputChars)
	asked := agent.Message{Role: "assistant", Content: out.Content}
	var results []agent.Message
	for _, c := range out.ToolCalls {
		args := strings.TrimSpace(c.Arguments)
		if args == "" {
			args = "{}"
		}
		var content string
		tool, known := tools[c.Name]
		switch {
		case !json.Valid([]byte(args)):
			args = "{}"
			content = "ERREUR : arguments JSON invalides, outil non exécuté — renvoie un objet JSON complet."
		case !known:
			content = fmt.Sprintf("ERREUR : outil inconnu %q.", c.Name)
		default:
			res, err := tool.Call(ctx, json.RawMessage(args))
			if err != nil {
				content = "ERREUR : " + err.Error()
			} else {
				content = res
			}
		}
		asked.ToolCalls = append(asked.ToolCalls, agent.ToolCall{ID: c.ID, Name: c.Name, Arguments: args})
		results = append(results, agent.Message{Role: "tool", ToolCallID: c.ID, Content: clip(content, limit)})
	}
	return append([]agent.Message{asked}, results...)
}

func toolSpecs(tools []mcp.Tool) []agent.ToolSpec {
	specs := make([]agent.ToolSpec, 0, len(tools))
	for _, t := range tools {
		params := t.Schema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		specs = append(specs, agent.ToolSpec{Name: t.Name, Description: t.Description, Parameters: params})
	}
	return specs
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "… (tronqué)"
}

const compactedNote = "(sortie compactée pour tenir dans le contexte — rappelle l'outil si tu en as besoin)"

func size(msgs []agent.Message) int {
	n := 0
	for _, m := range msgs {
		n += len([]rune(m.Content))
		for _, c := range m.ToolCalls {
			n += len(c.Arguments) + len(c.Name)
		}
	}
	return n
}

// compact remplace les plus anciennes sorties d'outils par une note tant
// que la conversation dépasse limit ; la plus récente reste intacte. Rend
// une copie : l'historique complet est gardé.
func compact(msgs []agent.Message, limit int) []agent.Message {
	if size(msgs) <= limit {
		return msgs
	}
	out := append([]agent.Message(nil), msgs...)
	lastTool := -1
	for i := range out {
		if out[i].Role == "tool" {
			lastTool = i
		}
	}
	for i := range out {
		if size(out) <= limit {
			break
		}
		if out[i].Role == "tool" && i != lastTool && out[i].Content != compactedNote {
			out[i].Content = compactedNote
		}
	}
	return out
}
