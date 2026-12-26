package main

import (
	"context"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/assistantlocal"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/models"
)

type nopRunner struct{}

func (nopRunner) Run(context.Context, assistant.Request) (assistant.Reply, error) {
	return assistant.Reply{}, nil
}

func baseModelConfig() assistantModelConfig {
	return assistantModelConfig{
		Claude: nopRunner{}, Local: true,
		LLMURL: "http://127.0.0.1:8081/v1", LLMModel: "qwen3-8b",
		AgentURL: "http://127.0.0.1:8081/v1", AgentModel: "qwen3-8b",
		AgentContextChars: 40000, AgentToolOutputChars: 12000, AgentMaxTokens: 8192,
		Gate: gate.New(1), GateWait: time.Minute, HTTPTimeout: 10 * time.Minute,
	}
}

func ids(opts []assistant.ModelOption) []string {
	var out []string
	for _, o := range opts {
		out = append(out, o.ID)
	}
	return out
}

func localRunner(t *testing.T, o assistant.ModelOption) assistantlocal.Runner {
	t.Helper()
	r, ok := o.Runner.(assistantlocal.Runner)
	if !ok {
		t.Fatalf("%s : moteur %T", o.ID, o.Runner)
	}
	return r
}

func TestAssistantModelOptions_ClaudeAndDocumentsLLM(t *testing.T) {
	cfg := baseModelConfig()
	opts := assistantModelOptions(cfg)
	if got := ids(opts); len(got) != 2 || got[0] != assistant.ModelClaude || got[1] != assistant.ModelLocalDocuments {
		t.Fatalf("options = %v", got)
	}
	if opts[0].Local || opts[0].Label != "Claude" {
		t.Errorf("Claude = %+v", opts[0])
	}
	o := opts[1]
	if !o.Local || o.Label != "qwen3-8b · local" {
		t.Errorf("local = %+v", o)
	}
	r := localRunner(t, o)
	if r.Profile != gate.Documents || r.Gate != cfg.Gate || !r.DisableThinking || r.ContextChars != 14000 || r.ToolOutputChars != 3000 || r.MaxSteps != 12 || r.GateWait != time.Minute {
		t.Errorf("runner = %+v", r)
	}
	m, ok := r.Model.(agent.HTTPModel)
	if !ok || m.BaseURL != cfg.LLMURL || m.Model != "qwen3-8b" || m.MaxTokens != 1024 || m.HTTP == nil {
		t.Errorf("modèle = %+v", r.Model)
	}
}

func TestAssistantModelOptions_WithoutClaude(t *testing.T) {
	cfg := baseModelConfig()
	cfg.Claude = nil
	if got := ids(assistantModelOptions(cfg)); len(got) != 1 || got[0] != assistant.ModelLocalDocuments {
		t.Errorf("options = %v", got)
	}
}

func TestAssistantModelOptions_LocalOff(t *testing.T) {
	cfg := baseModelConfig()
	cfg.Local = false
	cfg.AgentURL = "http://127.0.0.1:8082/v1"
	if got := ids(assistantModelOptions(cfg)); len(got) != 1 || got[0] != assistant.ModelClaude {
		t.Errorf("options = %v", got)
	}
}

func TestAssistantModelOptions_CodeModel(t *testing.T) {
	cfg := baseModelConfig()
	cfg.AgentURL, cfg.AgentModel = "http://127.0.0.1:8082/v1", "devstral"
	cfg.Profiles = map[string][]models.Server{"code": {{}}}
	opts := assistantModelOptions(cfg)
	if got := ids(opts); len(got) != 3 || got[2] != assistant.ModelLocalCode {
		t.Fatalf("options = %v", got)
	}
	o := opts[2]
	r := localRunner(t, o)
	if !o.Local || o.Label != "devstral · local" || r.Profile != gate.Code || r.ContextChars != 40000 || r.ToolOutputChars != 12000 {
		t.Errorf("option = %+v, runner = %+v", o, r)
	}
	if m := r.Model.(agent.HTTPModel); m.BaseURL != cfg.AgentURL || m.Model != "devstral" || m.MaxTokens != 8192 {
		t.Errorf("modèle = %+v", m)
	}
	// Sans profil « code » déclaré : pas de bascule.
	cfg.Profiles = nil
	if r := localRunner(t, assistantModelOptions(cfg)[2]); r.Profile != "" {
		t.Errorf("profil sans models-file = %q", r.Profile)
	}
}

func TestAssistantModelOptions_NoCodeModelWhenSameAsLLM(t *testing.T) {
	cfg := baseModelConfig()
	for _, url := range []string{"", cfg.LLMURL} {
		cfg.AgentURL = url
		if got := ids(assistantModelOptions(cfg)); len(got) != 2 {
			t.Errorf("agent-url %q : options = %v", url, got)
		}
	}
}

func TestAssistantModelOptions_None(t *testing.T) {
	cfg := baseModelConfig()
	cfg.Claude, cfg.Local = nil, false
	if got := assistantModelOptions(cfg); len(got) != 0 {
		t.Errorf("options = %v", ids(got))
	}
}
