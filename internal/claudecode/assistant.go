package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// toolServer : le nom du serveur d'outils de Jarvis vu par Claude (ses
// outils s'appellent mcp__jarvis__<nom>).
const toolServer = "jarvis"

// WebTools : les seuls outils intégrés offerts à l'assistant, quand
// l'utilisateur autorise le web pour une question (assistant.Request.Web).
var WebTools = []string{"WebSearch", "WebFetch"}

// webStep : une étape du flux qui est une recherche ou une page web, en
// étape de l'assistant (marquée Web, affichée en évidence). Les autres
// étapes (textes de Claude, outils de Jarvis) : ok=false.
func webStep(st tickets.AgentStep, now time.Time) (assistant.Step, bool) {
	summary, failed, errText := st.Summary, false, ""
	if rest, ok := strings.CutPrefix(summary, "⚠ Refusé : "); ok {
		summary, failed, errText = rest, true, "refusé : "+clip(st.Detail, 300)
	} else if rest, ok := strings.CutPrefix(summary, "⚠ "); ok {
		summary, failed, errText = rest, true, clip(st.Detail, 300)
		if strings.TrimSpace(errText) == "" {
			errText = "échec"
		}
	}
	for _, tool := range WebTools {
		if summary == tool || strings.HasPrefix(summary, tool+" ") {
			return assistant.Step{Tool: tool, Summary: summary, Web: true, Failed: failed, Error: errText, At: now}, true
		}
	}
	return assistant.Step{}, false
}

// Assistant fait répondre Claude pour l'assistant de Jarvis (jalon 55,
// assistant.Runner) : aucun outil intégré — ni fichier, ni terminal —,
// seulement les outils de Jarvis, servis par Hub le temps de la réponse
// derrière un jeton à usage unique ; et le web (WebTools) seulement quand
// l'utilisateur l'a autorisé pour la question.
type Assistant struct {
	Runner Runner
	Hub    *mcp.Hub
	// URL : l'adresse du Hub (mcp.Hub.Listen).
	URL string
}

func (a Assistant) Run(ctx context.Context, req assistant.Request) (assistant.Reply, error) {
	if a.Hub == nil || a.URL == "" {
		return assistant.Reply{}, errors.New("claude code : serveur d'outils non démarré")
	}
	token, closeHub, err := a.Hub.Open(mcp.Server{Name: toolServer, Tools: req.Tools})
	if err != nil {
		return assistant.Reply{}, err
	}
	defer closeHub()
	// Un dossier vide : Claude n'y trouve ni CLAUDE.md ni fichier, et la
	// configuration (qui porte le jeton) n'est lisible que par nous.
	dir, err := os.MkdirTemp("", "jarvis-assistant-")
	if err != nil {
		return assistant.Reply{}, fmt.Errorf("claude code : dossier de session : %w", err)
	}
	defer os.RemoveAll(dir)
	config, err := json.Marshal(map[string]any{"mcpServers": map[string]any{toolServer: map[string]any{
		"type": "http", "url": a.URL, "headers": map[string]string{"Authorization": "Bearer " + token},
	}}})
	if err != nil {
		return assistant.Reply{}, err
	}
	configPath := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		return assistant.Reply{}, fmt.Errorf("claude code : configuration des outils : %w", err)
	}
	tools := []string{"mcp__" + toolServer + "__*"}
	var builtins []string
	if req.Web {
		builtins = WebTools
		tools = append(tools, WebTools...)
	}
	// Les outils de Jarvis notent eux-mêmes ce qu'ils font ; les recherches
	// et pages web, elles, sont relevées dans le flux.
	onStep := func(st tickets.AgentStep) {
		if s, ok := webStep(st, time.Now()); ok && req.OnStep != nil {
			req.OnStep(s)
		}
	}
	res, err := a.Runner.Run(ctx, Request{
		Dir: dir, Prompt: req.Prompt,
		SystemPrompt: req.System, NoBuiltins: true, BuiltinTools: builtins, MCPConfig: configPath,
		Tools: tools,
	}, onStep)
	if err != nil {
		if until, ok := usageLimit(err.Error(), time.Now()); ok {
			return assistant.Reply{}, &assistant.DeferredError{Until: until, Reason: "limite d'usage de Claude atteinte"}
		}
		return assistant.Reply{}, err
	}
	return assistant.Reply{Text: res.Text, CostUSD: res.CostUSD, Turns: res.Turns}, nil
}

// usageLimit reconnaît, dans l'erreur d'une session, la limite d'usage de
// l'abonnement Claude, et l'heure de reprise si le CLI la donne.
//
// Heuristique assumée : le CLI ne rend pas d'erreur typée, seulement un
// texte (« Claude AI usage limit reached|<instant unix> », « 5-hour limit
// reached ∙ resets 3pm », « You've hit your limit · resets 3pm » — formats
// relevés, le vrai message n'a pas été observé ici). Non reconnue, l'erreur
// reste une erreur ordinaire : visible, jamais répétée en boucle. Sans heure
// de reprise lisible et future : une heure plus tard.
func usageLimit(msg string, now time.Time) (time.Time, bool) {
	lower := strings.ToLower(msg)
	i := strings.Index(lower, "limit reached")
	if i < 0 {
		if !strings.Contains(lower, "hit your limit") {
			return time.Time{}, false
		}
		return now.Add(time.Hour), true
	}
	rest := msg[i+len("limit reached"):]
	if strings.HasPrefix(rest, "|") {
		digits := rest[1:]
		if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
			digits = digits[:end]
		}
		if sec, err := strconv.ParseInt(digits, 10, 64); err == nil {
			if until := time.Unix(sec, 0); until.After(now) {
				return until, true
			}
		}
	}
	return now.Add(time.Hour), true
}
