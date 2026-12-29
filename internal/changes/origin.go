package changes

import "context"

// ByAssistant : l'opération a été produite par l'assistant (Op.By).
const ByAssistant = "assistant"

// Origin : qui produit les opérations d'un contexte, et si elles attendent
// une validation explicite. Posée par l'assistant autour de chacun de ses
// appels d'outils ; le Stager la recopie sur chaque opération, comme il
// recopie la portée.
type Origin struct {
	// By : "" (un humain) ou ByAssistant.
	By string
	// Ref : la réponse qui a produit l'opération ("<conversation>/<réponse>").
	Ref string
	// Hold : à valider explicitement — le commit automatique la laisse en
	// attente.
	Hold bool
}

type originKey struct{}

// WithOrigin rend un contexte qui porte l'origine o.
func WithOrigin(ctx context.Context, o Origin) context.Context {
	return context.WithValue(ctx, originKey{}, o)
}

// OriginFrom rend l'origine portée par le contexte, s'il y en a une.
func OriginFrom(ctx context.Context) (Origin, bool) {
	o, ok := ctx.Value(originKey{}).(Origin)
	return o, ok
}
