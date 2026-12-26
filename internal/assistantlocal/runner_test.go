package assistantlocal

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// fakeModel joue un scénario : chaque appel à Chat rend la réponse
// suivante, et garde ce qu'il a reçu.
type fakeModel struct {
	mu      sync.Mutex
	replies []agent.Message
	errs    []error
	calls   [][]agent.Message
	tools   [][]agent.ToolSpec
	during  func(ctx context.Context)
}

func (f *fakeModel) Chat(ctx context.Context, msgs []agent.Message, tools []agent.ToolSpec) (agent.Message, error) {
	f.mu.Lock()
	i := len(f.calls)
	f.calls = append(f.calls, append([]agent.Message(nil), msgs...))
	f.tools = append(f.tools, tools)
	during := f.during
	f.mu.Unlock()
	if during != nil {
		during(ctx)
	}
	if err := ctx.Err(); err != nil {
		return agent.Message{}, err
	}
	if i < len(f.errs) && f.errs[i] != nil {
		return agent.Message{}, f.errs[i]
	}
	if i >= len(f.replies) {
		return agent.Message{Role: "assistant", Content: "fin"}, nil
	}
	return f.replies[i], nil
}

func text(s string) agent.Message { return agent.Message{Role: "assistant", Content: s} }

func call(id, name, args string) agent.Message {
	return agent.Message{Role: "assistant", ToolCalls: []agent.ToolCall{{ID: id, Name: name, Arguments: args}}}
}

type toolLog struct {
	mu   sync.Mutex
	ctxs []context.Context
	args []string
}

func (l *toolLog) tool(name, out string, err error) mcp.Tool {
	return mcp.Tool{Name: name, Description: "outil " + name,
		Schema: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
		Call: func(ctx context.Context, raw json.RawMessage) (string, error) {
			l.mu.Lock()
			l.ctxs = append(l.ctxs, ctx)
			l.args = append(l.args, string(raw))
			l.mu.Unlock()
			return out, err
		}}
}

func req(tools ...mcp.Tool) assistant.Request {
	return assistant.Request{System: "Tu es l'assistant.", Prompt: "Quelles tâches ?", Tools: tools}
}

func TestRunner_AnswersWithoutTools(t *testing.T) {
	m := &fakeModel{replies: []agent.Message{text("  Rien à faire.  ")}}
	reply, err := Runner{Model: m}.Run(context.Background(), req())
	if err != nil || reply.Text != "Rien à faire." || reply.Turns != 1 || reply.CostUSD != 0 {
		t.Fatalf("Run = %+v, %v", reply, err)
	}
	msgs := m.calls[0]
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[0].Content != "Tu es l'assistant." || msgs[1].Role != "user" || msgs[1].Content != "Quelles tâches ?" {
		t.Errorf("messages = %+v", msgs)
	}
}

type ctxKey struct{}

func TestRunner_CallsToolsThenAnswers(t *testing.T) {
	var log toolLog
	m := &fakeModel{replies: []agent.Message{call("c1", "search_tasks", `{"q":"loyer"}`), text("Une tâche : loyer.")}}
	ctx := context.WithValue(context.Background(), ctxKey{}, "marque")
	reply, err := Runner{Model: m}.Run(ctx, req(log.tool("search_tasks", `[{"title":"loyer"}]`, nil)))
	if err != nil || reply.Text != "Une tâche : loyer." || reply.Turns != 2 {
		t.Fatalf("Run = %+v, %v", reply, err)
	}
	if len(log.args) != 1 || log.args[0] != `{"q":"loyer"}` {
		t.Fatalf("appels de l'outil = %v", log.args)
	}
	// Le contexte de Run arrive jusqu'à l'outil (portée et origine).
	if log.ctxs[0].Value(ctxKey{}) != "marque" {
		t.Error("l'outil n'a pas reçu le contexte de Run")
	}
	second := m.calls[1]
	last := second[len(second)-1]
	if last.Role != "tool" || last.ToolCallID != "c1" || last.Content != `[{"title":"loyer"}]` {
		t.Errorf("résultat rendu au modèle = %+v", last)
	}
	if prev := second[len(second)-2]; len(prev.ToolCalls) != 1 || prev.ToolCalls[0].Name != "search_tasks" {
		t.Errorf("appel gardé dans l'historique = %+v", prev)
	}
}

func TestRunner_ToolErrorIsGivenToModel(t *testing.T) {
	var log toolLog
	m := &fakeModel{replies: []agent.Message{call("c1", "create_task", `{}`), text("Échec, désolé.")}}
	reply, err := Runner{Model: m}.Run(context.Background(), req(log.tool("create_task", "", errors.New("titre vide"))))
	if err != nil || reply.Text != "Échec, désolé." {
		t.Fatalf("Run = %+v, %v", reply, err)
	}
	last := m.calls[1][len(m.calls[1])-1]
	if !strings.HasPrefix(last.Content, "ERREUR") || !strings.Contains(last.Content, "titre vide") {
		t.Errorf("résultat = %q", last.Content)
	}
}

func TestRunner_UnknownToolAndInvalidArguments(t *testing.T) {
	var log toolLog
	m := &fakeModel{replies: []agent.Message{
		call("c1", "delete_everything", `{}`),
		call("c2", "search_tasks", `{"q": "loy`),
		text("ok"),
	}}
	if _, err := (Runner{Model: m}).Run(context.Background(), req(log.tool("search_tasks", "[]", nil))); err != nil {
		t.Fatal(err)
	}
	if len(log.args) != 0 {
		t.Errorf("outil exécuté malgré des arguments invalides : %v", log.args)
	}
	unknown := m.calls[1][len(m.calls[1])-1]
	if !strings.Contains(unknown.Content, "outil inconnu") {
		t.Errorf("outil inconnu : %q", unknown.Content)
	}
	final := m.calls[2]
	bad := final[len(final)-1]
	if !strings.Contains(bad.Content, "JSON") {
		t.Errorf("arguments invalides : %q", bad.Content)
	}
	// Les arguments invalides ne sont pas renvoyés tels quels (llama.cpp
	// répond 500 en les relisant).
	for _, msg := range final {
		for _, c := range msg.ToolCalls {
			if !json.Valid([]byte(c.Arguments)) {
				t.Errorf("arguments invalides dans l'historique : %q", c.Arguments)
			}
		}
	}
}

func TestRunner_ToolSpecsFromMCPTools(t *testing.T) {
	var log toolLog
	bare := mcp.Tool{Name: "list_folders", Description: "dossiers", Call: func(context.Context, json.RawMessage) (string, error) { return "", nil }}
	m := &fakeModel{replies: []agent.Message{text("ok")}}
	if _, err := (Runner{Model: m}).Run(context.Background(), req(log.tool("search_tasks", "", nil), bare)); err != nil {
		t.Fatal(err)
	}
	specs := m.tools[0]
	if len(specs) != 2 || specs[0].Name != "search_tasks" || specs[0].Description != "outil search_tasks" || specs[0].Parameters["type"] != "object" {
		t.Fatalf("specs = %+v", specs)
	}
	if specs[1].Parameters == nil || specs[1].Parameters["type"] != "object" {
		t.Errorf("schéma absent : %+v", specs[1].Parameters)
	}
}

func TestRunner_MaxSteps(t *testing.T) {
	var log toolLog
	var replies []agent.Message
	for i := 0; i < 5; i++ {
		replies = append(replies, call("c", "search_tasks", `{"q":"x"}`))
	}
	m := &fakeModel{replies: append(replies[:3:3], text("Voici ce que j'ai."))}
	reply, err := Runner{Model: m, MaxSteps: 3}.Run(context.Background(), req(log.tool("search_tasks", "[]", nil)))
	if err != nil || reply.Text != "Voici ce que j'ai." {
		t.Fatalf("Run = %+v, %v", reply, err)
	}
	if len(m.calls) != 4 || m.tools[3] != nil {
		t.Fatalf("%d appels, outils du dernier = %v", len(m.calls), m.tools[len(m.tools)-1])
	}
	lastMsgs := m.calls[3]
	if !strings.Contains(lastMsgs[len(lastMsgs)-1].Content, "réponds maintenant") {
		t.Errorf("consigne finale = %q", lastMsgs[len(lastMsgs)-1].Content)
	}
	// Une réponse finale vide est une erreur.
	m2 := &fakeModel{replies: append(replies[:3:3], text("  "))}
	if _, err := (Runner{Model: m2, MaxSteps: 3}).Run(context.Background(), req(log.tool("search_tasks", "[]", nil))); err == nil {
		t.Error("réponse vide : pas d'erreur")
	}
}

func TestRunner_CompactsOldToolOutputs(t *testing.T) {
	var log toolLog
	big := strings.Repeat("a", 5000)
	m := &fakeModel{replies: []agent.Message{
		call("c1", "read_note", `{}`), call("c2", "read_note", `{}`), call("c3", "read_note", `{}`), text("ok"),
	}}
	r := Runner{Model: m, ContextChars: 4000, ToolOutputChars: 1500}
	if _, err := r.Run(context.Background(), req(log.tool("read_note", big, nil))); err != nil {
		t.Fatal(err)
	}
	final := m.calls[3]
	var tools []agent.Message
	for _, msg := range final {
		if msg.Role == "tool" {
			tools = append(tools, msg)
		}
	}
	if len(tools) != 3 {
		t.Fatalf("%d sorties d'outils", len(tools))
	}
	for _, tm := range tools {
		if len([]rune(tm.Content)) > 1600 {
			t.Errorf("sortie de %d caractères (borne 1500)", len([]rune(tm.Content)))
		}
	}
	if !strings.Contains(tools[0].Content, "compactée") {
		t.Errorf("ancienne sortie non compactée : %.80q", tools[0].Content)
	}
	if !strings.HasPrefix(tools[2].Content, "aaaa") {
		t.Errorf("la plus récente n'est pas intacte : %.80q", tools[2].Content)
	}
	if final[0].Content != "Tu es l'assistant." {
		t.Error("le message système a été touché")
	}
}

func TestRunner_StripsThinking(t *testing.T) {
	m := &fakeModel{replies: []agent.Message{text("<think>je réfléchis</think>\nLa réponse.")}}
	reply, err := Runner{Model: m, DisableThinking: true}.Run(context.Background(), req())
	if err != nil || reply.Text != "La réponse." {
		t.Fatalf("Run = %+v, %v", reply, err)
	}
	if !strings.Contains(m.calls[0][0].Content, "/no_think") {
		t.Errorf("système = %q", m.calls[0][0].Content)
	}
	m2 := &fakeModel{replies: []agent.Message{text("ok")}}
	if _, err := (Runner{Model: m2}).Run(context.Background(), req()); err != nil || strings.Contains(m2.calls[0][0].Content, "/no_think") {
		t.Errorf("sans DisableThinking : %q, %v", m2.calls[0][0].Content, err)
	}
}

func TestRunner_HoldsGateDuringWholeAnswer(t *testing.T) {
	g := gate.New(1)
	var mu sync.Mutex
	var profiles []string
	g.Switch = func(ctx context.Context, profile string) error {
		mu.Lock()
		profiles = append(profiles, profile)
		mu.Unlock()
		return nil
	}
	var log toolLog
	m := &fakeModel{replies: []agent.Message{call("c1", "search_tasks", `{}`), text("ok")}}
	m.during = func(context.Context) {
		// Pendant chaque appel au modèle, la file est tenue.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if release, err := g.AcquireFair(ctx, "", ""); err == nil {
			release()
			t.Error("la file des modèles est libre pendant la réponse")
		}
	}
	ctx := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "envA", User: "alice"})
	if _, err := (Runner{Model: m, Gate: g, Profile: gate.Documents}).Run(ctx, req(log.tool("search_tasks", "[]", nil))); err != nil {
		t.Fatal(err)
	}
	if len(profiles) != 1 || profiles[0] != gate.Documents {
		t.Errorf("profils chargés = %v", profiles)
	}
	// Rendue à la fin, succès comme erreur.
	check := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		release, err := g.AcquireFair(ctx, "", "")
		if err != nil {
			t.Fatalf("file non rendue : %v", err)
		}
		release()
	}
	check()
	bad := &fakeModel{errs: []error{errors.New("HTTP 500")}}
	if _, err := (Runner{Model: bad, Gate: g}).Run(ctx, req()); err == nil {
		t.Fatal("erreur du modèle non rendue")
	}
	check()
}

func TestRunner_GateBusyIsDeferred(t *testing.T) {
	g := gate.New(1)
	release := g.Acquire()
	defer release()
	m := &fakeModel{}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	_, err := Runner{Model: m, Gate: g, GateWait: 50 * time.Millisecond, Now: func() time.Time { return now }}.Run(context.Background(), req())
	var d *assistant.DeferredError
	if !errors.As(err, &d) || !d.Until.After(now) || !strings.Contains(d.Reason, "modèles locaux occupés") {
		t.Fatalf("erreur = %v", err)
	}
	if len(m.calls) != 0 {
		t.Error("le modèle a été appelé sans la file")
	}
}

func TestRunner_ModelErrorIsReturned(t *testing.T) {
	m := &fakeModel{errs: []error{errors.New("Context size has been exceeded")}}
	_, err := Runner{Model: m}.Run(context.Background(), req())
	if err == nil || !strings.Contains(err.Error(), "Context size") {
		t.Errorf("erreur = %v", err)
	}
}

func TestRunner_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := &fakeModel{}
	if _, err := (Runner{Model: m}).Run(ctx, req()); !errors.Is(err, context.Canceled) {
		t.Errorf("erreur = %v", err)
	}
	// Annulé pendant l'attente de la file : pas un report.
	g := gate.New(1)
	release := g.Acquire()
	defer release()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	_, err := Runner{Model: m, Gate: g, GateWait: time.Minute}.Run(ctx2, req())
	var d *assistant.DeferredError
	if err == nil || errors.As(err, &d) {
		t.Errorf("annulation pendant l'attente : %v", err)
	}
}
