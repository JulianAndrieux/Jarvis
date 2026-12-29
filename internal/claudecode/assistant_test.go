package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// toolCallingRunner joue Claude : il lit la configuration qu'on lui donne
// et appelle un outil du serveur avec le jeton, comme le vrai CLI.
type toolCallingRunner struct {
	req      Request
	config   []byte
	toolText string
	status   int
}

func (r *toolCallingRunner) Run(ctx context.Context, req Request, _ func(tickets.AgentStep)) (Result, error) {
	r.req = req
	r.config, _ = os.ReadFile(req.MCPConfig)
	var cfg struct {
		Servers map[string]struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	json.Unmarshal(r.config, &cfg)
	srv := cfg.Servers["jarvis"]
	call, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ping_jarvis","arguments":{}}}`))
	call.Header.Set("Authorization", srv.Headers["Authorization"])
	resp, err := http.DefaultClient.Do(call)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	r.status = resp.StatusCode
	var out struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	json.NewDecoder(resp.Body).Decode(&out)
	if len(out.Result.Content) > 0 {
		r.toolText = out.Result.Content[0].Text
	}
	return Result{Text: "réponse", CostUSD: 0.01, Turns: 2}, nil
}

func TestAssistant_OffersOnlyJarvisToolsBehindAToken(t *testing.T) {
	hub := mcp.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	url, err := hub.Listen(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runner := &toolCallingRunner{}
	tools := []mcp.Tool{{Name: "ping_jarvis", Call: func(context.Context, json.RawMessage) (string, error) { return "pong", nil }}}
	reply, err := Assistant{Runner: runner, Hub: hub, URL: url}.Run(ctx, assistant.Request{System: "consignes", Prompt: "question", Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Text != "réponse" || reply.CostUSD != 0.01 || reply.Turns != 2 {
		t.Errorf("réponse = %+v", reply)
	}
	// Claude a pu appeler l'outil de Jarvis pendant la session.
	if runner.status != 200 || runner.toolText != "pong" {
		t.Errorf("appel d'outil = %d %q", runner.status, runner.toolText)
	}
	req := runner.req
	if !req.NoBuiltins || req.SystemPrompt != "consignes" || req.System != "" || req.Edit || req.Prompt != "question" {
		t.Errorf("session = %+v", req)
	}
	if len(req.Tools) != 1 || req.Tools[0] != "mcp__jarvis__*" || len(req.BuiltinTools) != 0 {
		t.Errorf("outils autorisés = %v, intégrés = %v", req.Tools, req.BuiltinTools)
	}
	// Après la réponse : le dossier de session a disparu et le jeton ne
	// vaut plus rien.
	if _, err := os.Stat(req.Dir); !os.IsNotExist(err) {
		t.Errorf("dossier de session encore là : %v", err)
	}
	var cfg struct {
		Servers map[string]struct {
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	json.Unmarshal(runner.config, &cfg)
	again, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)))
	again.Header.Set("Authorization", cfg.Servers["jarvis"].Headers["Authorization"])
	resp, err := http.DefaultClient.Do(again)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("jeton encore valable après la réponse : %d", resp.StatusCode)
	}
}

func TestUsageLimit_Recognized(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	until, ok := usageLimit("claude code : session en échec (error_during_execution) Claude AI usage limit reached|1829660400", now)
	if !ok || !until.Equal(time.Unix(1829660400, 0)) {
		t.Errorf("avec heure de reprise : %s, %v", until, ok)
	}
	for _, msg := range []string{
		"5-hour limit reached ∙ resets 3pm",
		"You've hit your limit · resets 3pm",
		"claude code : session en échec (success) CLAUDE AI USAGE LIMIT REACHED",
	} {
		until, ok := usageLimit(msg, now)
		if !ok || !until.Equal(now.Add(time.Hour)) {
			t.Errorf("%q : %s, %v", msg, until, ok)
		}
	}
	// Une heure de reprise illisible ou passée : une heure plus tard.
	if until, ok := usageLimit("usage limit reached|abc", now); !ok || !until.Equal(now.Add(time.Hour)) {
		t.Errorf("heure illisible : %s, %v", until, ok)
	}
	if until, ok := usageLimit("usage limit reached|1000", now); !ok || !until.Equal(now.Add(time.Hour)) {
		t.Errorf("heure passée : %s, %v", until, ok)
	}
}

func TestUsageLimit_OrdinaryErrorsAreNot(t *testing.T) {
	for _, msg := range []string{
		"claude code : session en échec (error_max_turns) ",
		"claude code : lancement impossible (claude) : exec: not found",
		"context deadline exceeded",
		"rate limit of the tool server",
	} {
		if _, ok := usageLimit(msg, time.Now()); ok {
			t.Errorf("%q reconnue comme une limite d'usage", msg)
		}
	}
}

type failingRunner struct{ err error }

func (r failingRunner) Run(context.Context, Request, func(tickets.AgentStep)) (Result, error) {
	return Result{}, r.err
}

func TestAssistant_UsageLimitIsDeferred(t *testing.T) {
	hub := mcp.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	url, err := hub.Listen(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := Assistant{Runner: failingRunner{errors.New("claude code : session en échec (error_during_execution) Claude AI usage limit reached|1829660400")}, Hub: hub, URL: url}
	_, err = a.Run(ctx, assistant.Request{Prompt: "q"})
	var d *assistant.DeferredError
	if !errors.Is(err, assistant.ErrDeferred) || !errors.As(err, &d) || !d.Until.Equal(time.Unix(1829660400, 0)) {
		t.Fatalf("erreur = %v", err)
	}
	if !strings.Contains(d.Reason, "limite d'usage") {
		t.Errorf("raison = %q", d.Reason)
	}
	// Une autre erreur passe telle quelle.
	a.Runner = failingRunner{errors.New("claude code : session en échec (error_max_turns)")}
	if _, err := a.Run(ctx, assistant.Request{Prompt: "q"}); err == nil || errors.Is(err, assistant.ErrDeferred) {
		t.Errorf("erreur ordinaire = %v", err)
	}
}

func TestAssistant_NeedsTheToolServer(t *testing.T) {
	if _, err := (Assistant{Runner: &toolCallingRunner{}}).Run(context.Background(), assistant.Request{Prompt: "q"}); err == nil {
		t.Error("réponse sans serveur d'outils")
	}
}
