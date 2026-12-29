package templates

// actionSteps : ce que l'assistant a modifié (ou tenté de modifier), et
// tout ce qui a échoué — ce que l'utilisateur doit voir sans déplier. Les
// étapes web ont leur propre bloc (webSteps).
func actionSteps(steps []AssistantStep) []AssistantStep {
	var out []AssistantStep
	for _, s := range steps {
		if !s.Web && (s.Action || s.Failed) {
			out = append(out, s)
		}
	}
	return out
}

// readSteps : les lectures réussies (hors web).
func readSteps(steps []AssistantStep) []AssistantStep {
	var out []AssistantStep
	for _, s := range steps {
		if !s.Web && !s.Action && !s.Failed {
			out = append(out, s)
		}
	}
	return out
}

// webSteps : les recherches et pages web — toujours visibles, jamais
// repliées.
func webSteps(steps []AssistantStep) []AssistantStep {
	var out []AssistantStep
	for _, s := range steps {
		if s.Web {
			out = append(out, s)
		}
	}
	return out
}
