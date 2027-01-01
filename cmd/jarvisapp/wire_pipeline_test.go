package main

import (
	"context"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/vlm"
)

func testAgentRegistry(t *testing.T) *agents.Registry {
	t.Helper()
	reg, err := agents.NewRegistry(context.Background(), agents.NewFakeStore(), agents.Defaults(agents.Models{Documents: "m", Tickets: "m"}))
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestNewLLMClient(t *testing.T) {
	c := newLLMClient(modelFlags{LLMURL: "http://l", LLMModel: "m", LLMVersion: "v", LLMTimeout: 3 * time.Second})
	if c.BaseURL != "http://l" || c.Model != "m" || c.ModelVersion != "v" || !c.DisableThinking || c.HTTP.Timeout != 3*time.Second {
		t.Errorf("%+v", c)
	}
}

func TestNewPipeline(t *testing.T) {
	m := modelFlags{VLMURL: "http://v", VLMModel: "o", VLMVersion: "q", VLMTimeout: 7 * time.Second, LLMTimeout: 5 * time.Second,
		DPI: 123, VLMConcurrency: 2, LLMConcurrency: 3}
	types := doctype.NewDefaultRegistry()
	p := newPipeline(m, newLLMClient(m), testAgentRegistry(t), types, sandboxSetup{})
	if p.DPI != 123 || p.VLMConcurrency != 2 || p.LLMConcurrency != 3 {
		t.Errorf("réglages : %d %d %d", p.DPI, p.VLMConcurrency, p.LLMConcurrency)
	}
	v, ok := p.VLM.(vlm.HTTPClient)
	if !ok || v.BaseURL != "http://v" || v.Model != "o" || v.ModelVersion != "q" || v.HTTP.Timeout != 7*time.Second {
		t.Errorf("VLM : %+v", p.VLM)
	}
	if p.Classifier == nil || p.ExtractionPrompt == nil {
		t.Error("classification ou prompt d'extraction absent")
	}
	if p.Registry != types {
		t.Error("registre des types non transmis")
	}
	if p.TextExtractor == nil || p.Renderer == nil || p.BBox == nil {
		t.Error("étage manquant")
	}
}
