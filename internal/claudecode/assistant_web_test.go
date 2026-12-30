package claudecode

import (
	"context"
	"slices"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/mcp"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

// stepRunner : une session factice qui garde sa demande et rejoue des
// étapes du flux.
type stepRunner struct {
	req   Request
	steps []tickets.AgentStep
}

func (r *stepRunner) Run(_ context.Context, req Request, onStep func(tickets.AgentStep)) (Result, error) {
	r.req = req
	for _, s := range r.steps {
		onStep(s)
	}
	return Result{Text: "ok"}, nil
}

func runWithHub(t *testing.T, runner Runner, req assistant.Request) {
	t.Helper()
	hub := mcp.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	url, err := hub.Listen(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Assistant{Runner: runner, Hub: hub, URL: url}).Run(ctx, req); err != nil {
		t.Fatal(err)
	}
}

func TestAssistant_WebSession(t *testing.T) {
	runner := &stepRunner{}
	runWithHub(t, runner, assistant.Request{System: "c", Prompt: "q", Web: true})
	req := runner.req
	if !req.NoBuiltins || !slices.Equal(req.BuiltinTools, WebTools) ||
		!slices.Equal(req.Tools, []string{"mcp__jarvis__*", "WebSearch", "WebFetch"}) {
		t.Errorf("session = builtins %v, outils %v", req.BuiltinTools, req.Tools)
	}
	if !slices.Equal(WebTools, []string{"WebSearch", "WebFetch"}) {
		t.Errorf("WebTools = %v", WebTools)
	}
}

func TestAssistant_ForwardsWebSteps(t *testing.T) {
	runner := &stepRunner{steps: []tickets.AgentStep{
		{Summary: "Claude : je cherche"},
		{Summary: "mcp__jarvis__search_notes"},
		{Summary: "WebSearch « météo Luxembourg »", Detail: "résultats"},
		{Summary: "⚠ WebFetch https://ex.com", Detail: "404"},
		{Summary: "⚠ Refusé : WebFetch", Detail: "requires approval"},
		{Summary: "WebSearchX truc"},
	}}
	var got []assistant.Step
	runWithHub(t, runner, assistant.Request{Prompt: "q", Web: true, OnStep: func(s assistant.Step) { got = append(got, s) }})
	if len(got) != 3 {
		t.Fatalf("étapes = %+v", got)
	}
	for i, tool := range []string{"WebSearch", "WebFetch", "WebFetch"} {
		if got[i].Tool != tool || !got[i].Web || got[i].At.IsZero() {
			t.Errorf("étape %d = %+v", i, got[i])
		}
	}
	if got[0].Failed || got[0].Summary != "WebSearch « météo Luxembourg »" {
		t.Errorf("recherche = %+v", got[0])
	}
	if !got[1].Failed || got[1].Error != "404" || got[1].Summary != "WebFetch https://ex.com" {
		t.Errorf("page en échec = %+v", got[1])
	}
	if !got[2].Failed || got[2].Error == "" || got[2].Summary != "WebFetch" {
		t.Errorf("refus = %+v", got[2])
	}
	// Sans OnStep : pas de panique.
	runWithHub(t, &stepRunner{steps: runner.steps}, assistant.Request{Prompt: "q", Web: true})
}
