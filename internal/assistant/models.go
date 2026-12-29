package assistant

import "errors"

// Identifiants des modèles que l'utilisateur peut choisir pour l'assistant
// (ticket « Assistant avec d'autres modèles »).
const (
	// ModelClaude : Claude Code — ce que l'assistant lit part à l'API
	// d'Anthropic (exception n° 9).
	ModelClaude = "claude"
	// ModelLocalDocuments : le LLM local des documents (--llm-url).
	ModelLocalDocuments = "local-documents"
	// ModelLocalCode : le modèle local de l'agent des tickets (--agent-url).
	ModelLocalCode = "local-code"
)

// ModelOption : un modèle proposé à l'utilisateur.
type ModelOption struct {
	ID string
	// Label : ce qui est affiché, et gardé avec chaque réponse
	// (Message.Model, provenance).
	Label string
	// Local : rien ne sort de la machine.
	Local bool
	// Web : le modèle peut lire le web sur autorisation par question
	// (Claude seulement, --assistant-web).
	Web    bool
	Runner Runner
}

// ErrUnknownModel : modèle demandé absent des options.
var ErrUnknownModel = errors.New("assistant: modèle inconnu")

// PickModel : l'option wanted si elle est proposée, sinon fallback, sinon
// la première. ok=false si aucune option.
func PickModel(options []ModelOption, wanted, fallback string) (ModelOption, bool) {
	if len(options) == 0 {
		return ModelOption{}, false
	}
	for _, id := range []string{wanted, fallback} {
		if id == "" {
			continue
		}
		for _, o := range options {
			if o.ID == id {
				return o, true
			}
		}
	}
	return options[0], true
}
