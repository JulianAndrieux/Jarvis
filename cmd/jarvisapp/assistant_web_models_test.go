package main

import (
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
)

// Ticket « recherche et lecture web » : seul Claude peut lire le web, et
// seulement avec --assistant-web.
func TestAssistantModelOptions_ClaudeWeb(t *testing.T) {
	cfg := baseModelConfig()
	cfg.AgentURL = "http://127.0.0.1:8082/v1"
	cfg.Web = true
	opts := assistantModelOptions(cfg)
	if len(opts) != 3 {
		t.Fatalf("options = %v", ids(opts))
	}
	for _, o := range opts {
		if o.Web != (o.ID == assistant.ModelClaude) {
			t.Errorf("%s : Web = %v", o.ID, o.Web)
		}
	}
	cfg.Web = false
	for _, o := range assistantModelOptions(cfg) {
		if o.Web {
			t.Errorf("%s : web avec --assistant-web=false", o.ID)
		}
	}
}
