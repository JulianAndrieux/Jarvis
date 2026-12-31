package webguard

import "net/http"

// FrameAncestors : la directive CSP qui interdit l'encadrement par une
// autre origine (audit SEC-02, clickjacking). 'self' plutôt que 'none' :
// Jarvis encadre lui-même ses aperçus (PDF, aperçus natifs en bac à sable).
// Un handler qui pose sa propre Content-Security-Policy par Header().Set
// remplace celle de SecurityHeaders : il doit inclure cette directive.
const FrameAncestors = "frame-ancestors 'self'"

// PageCSP : la politique des pages de Jarvis (audit SEC-02, CSP complète).
// Aucun script inline ni eval : tout le JavaScript est servi depuis
// /static/ (htmx.min.js, app.js, notifications.js). Styles inline admis (le
// <style> du layout, les style=, les indicateurs d'htmx). Ni object-src (la
// visionneuse PDF du navigateur dans une iframe) ni form-action (la
// connexion redirige vers Google) : default-src 'self' couvre le premier.
const PageCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; media-src 'self'; font-src 'self' data:; connect-src 'self'; " +
	"base-uri 'self'; " + FrameAncestors

// SecurityHeaders pose sur chaque réponse les en-têtes qui empêchent une
// page tierce d'encadrer Jarvis pour faire cliquer l'utilisateur (le
// contrôle d'origine ne l'empêche pas : un clic dans le cadre est une
// requête de même origine), le reniflage de type, et la fuite de l'adresse
// des pages vers les liens sortants, et tout script inline (PageCSP). Les
// en-têtes sont posés avant le handler suivant, qui peut les remplacer : sa
// CSP doit inclure FrameAncestors et ne rien relâcher sur les scripts.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", PageCSP)
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
