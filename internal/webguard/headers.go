package webguard

import "net/http"

// FrameAncestors : la directive CSP qui interdit l'encadrement par une
// autre origine (audit SEC-02, clickjacking). 'self' plutôt que 'none' :
// Jarvis encadre lui-même ses aperçus (PDF, aperçus natifs en bac à sable).
// Un handler qui pose sa propre Content-Security-Policy par Header().Set
// remplace celle de SecurityHeaders : il doit inclure cette directive.
const FrameAncestors = "frame-ancestors 'self'"

// SecurityHeaders pose sur chaque réponse les en-têtes qui empêchent une
// page tierce d'encadrer Jarvis pour faire cliquer l'utilisateur (le
// contrôle d'origine ne l'empêche pas : un clic dans le cadre est une
// requête de même origine), le reniflage de type, et la fuite de l'adresse
// des pages vers les liens sortants. Les en-têtes sont posés avant le
// handler suivant, qui peut les durcir.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", FrameAncestors)
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
