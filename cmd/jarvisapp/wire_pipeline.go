package main

import (
	"net/http"

	"github.com/JulianAndrieux/Jarvis/internal/agents"
	"github.com/JulianAndrieux/Jarvis/internal/bbox"
	"github.com/JulianAndrieux/Jarvis/internal/classify"
	"github.com/JulianAndrieux/Jarvis/internal/doctype"
	"github.com/JulianAndrieux/Jarvis/internal/llm"
	"github.com/JulianAndrieux/Jarvis/internal/parsing"
	"github.com/JulianAndrieux/Jarvis/internal/pipeline"
	"github.com/JulianAndrieux/Jarvis/internal/triage"
	"github.com/JulianAndrieux/Jarvis/internal/vlm"
)

// newLLMClient : le LLM des documents (extraction, classification, tri des
// emails, mots-clés des marchés).
func newLLMClient(m modelFlags) llm.HTTPClient {
	return llm.HTTPClient{
		BaseURL:      m.LLMURL,
		Model:        m.LLMModel,
		ModelVersion: m.LLMVersion,
		HTTP:         &http.Client{Timeout: m.LLMTimeout},
		// Voir cmd/jarvis/process.go et CLAUDE.md (jalon 10 finding 4
		// / jalon 11) : Qwen3 peut sinon générer un nombre de tokens
		// très variable sur du contenu ambigu.
		DisableThinking: true,
	}
}

// newPipeline : triage → parsing (VLM) → extraction (LLM).
func newPipeline(m modelFlags, llmClient llm.HTTPClient, reg *agents.Registry, types *doctype.Registry, sb sandboxSetup) pipeline.Pipeline {
	return pipeline.Pipeline{
		TextExtractor: triage.PdftotextExtractor{Sandbox: sb.SB},
		Renderer:      parsing.PdftoppmRenderer{Sandbox: sb.SB},
		BBox:          bbox.PdftotextBBoxExtractor{Sandbox: sb.SB},
		VLM: vlm.HTTPClient{
			BaseURL:      m.VLMURL,
			Model:        m.VLMModel,
			ModelVersion: m.VLMVersion,
			HTTP:         &http.Client{Timeout: m.VLMTimeout},
		},
		DPI: m.DPI,
		LLM: llmClient,
		// Classifier réutilise le même LLM d'extraction (aucun nouveau
		// modèle choisi) pour déterminer automatiquement le type de
		// document à l'upload — voir CLAUDE.md, "Upload : classification
		// automatique".
		Classifier:       classify.LLMClassifier{Client: llmClient, Prompt: reg.PromptFunc(agents.Classification)},
		ExtractionPrompt: reg.PromptFunc(agents.Extraction),
		Registry:         types,
		// Jalon 21 puis correction (voir CLAUDE.md) : VLM et extraction LLM
		// ont chacun leur propre borne de parallélisme — le VLM (appels
		// multimodaux) sature vite en parallèle sur ce matériel, l'extraction
		// LLM (texte) reste sûre et bénéfique en parallèle.
		VLMConcurrency: m.VLMConcurrency,
		LLMConcurrency: m.LLMConcurrency,
	}
}
