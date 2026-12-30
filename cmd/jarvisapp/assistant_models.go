package main

import (
	"net/http"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/agent"
	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/assistantlocal"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/models"
)

// assistantModelConfig : ce qu'il faut pour construire les modèles proposés
// à l'utilisateur pour l'assistant (ticket « Assistant avec d'autres
// modèles »).
type assistantModelConfig struct {
	// Claude : le moteur Claude Code (nil : introuvable).
	Claude assistant.Runner
	// Web : Claude peut lire le web sur autorisation par question
	// (--assistant-web).
	Web bool
	// Local : proposer les modèles locaux (--assistant-local).
	Local                bool
	LLMURL, LLMModel     string
	AgentURL, AgentModel string
	AgentContextChars    int
	AgentToolOutputChars int
	AgentMaxTokens       int
	AgentThinking        bool
	Gate                 *gate.Gate
	// Profiles : les profils de --models-file (nil : pas de bascule).
	Profiles    map[string][]models.Server
	GateWait    time.Duration
	HTTPTimeout time.Duration
}

// assistantModelOptions : Claude s'il est trouvé, puis le LLM des documents,
// puis le modèle de l'agent des tickets s'il est servi ailleurs. Une liste
// vide : assistant désactivé.
func assistantModelOptions(cfg assistantModelConfig) []assistant.ModelOption {
	var opts []assistant.ModelOption
	if cfg.Claude != nil {
		opts = append(opts, assistant.ModelOption{ID: assistant.ModelClaude, Label: "Claude", Web: cfg.Web, Runner: cfg.Claude})
	}
	if !cfg.Local {
		return opts
	}
	client := &http.Client{Timeout: cfg.HTTPTimeout}
	if cfg.LLMURL != "" {
		// Qwen3-8B à 8192 jetons : budgets serrés, réponse bornée, sans
		// réflexion (cf. jalon 11).
		opts = append(opts, assistant.ModelOption{
			ID: assistant.ModelLocalDocuments, Label: cfg.LLMModel + " · local", Local: true,
			Runner: assistantlocal.Runner{
				Model: agent.HTTPModel{BaseURL: cfg.LLMURL, Model: cfg.LLMModel, HTTP: client, MaxTokens: 1024},
				Gate:  cfg.Gate, Profile: gate.Documents, GateWait: cfg.GateWait,
				MaxSteps: 12, ContextChars: 14000, ToolOutputChars: 3000, DisableThinking: true,
			},
		})
	}
	if cfg.AgentURL != "" && cfg.AgentURL != cfg.LLMURL {
		profile := ""
		if _, ok := cfg.Profiles[gate.Code]; ok {
			profile = gate.Code
		}
		opts = append(opts, assistant.ModelOption{
			ID: assistant.ModelLocalCode, Label: cfg.AgentModel + " · local", Local: true,
			Runner: assistantlocal.Runner{
				Model: agent.HTTPModel{BaseURL: cfg.AgentURL, Model: cfg.AgentModel, HTTP: client, MaxTokens: cfg.AgentMaxTokens},
				Gate:  cfg.Gate, Profile: profile, GateWait: cfg.GateWait,
				ContextChars: cfg.AgentContextChars, ToolOutputChars: cfg.AgentToolOutputChars, DisableThinking: !cfg.AgentThinking,
			},
		})
	}
	return opts
}
