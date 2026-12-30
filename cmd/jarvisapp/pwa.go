package main

// Ticket « Version iPhone » : Jarvis s'installe sur l'écran d'accueil
// comme une application (Safari › Partager › « Sur l'écran d'accueil »).
// Il suffit d'un manifeste et d'icônes ; aucun service worker : les pages
// portent des données privées (emails, documents, IBAN), les garder en
// cache sur le téléphone en ferait une copie de plus.
//
// Manifeste et icônes sont publics (iOS va chercher l'icône sans cookie)
// et ne contiennent rien de privé : ni environnement, ni nom d'user.

import (
	"log"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/appicon"
)

// appIconSizes : liste blanche des tailles servies (180 : iPhone ; 192 et
// 512 : manifeste). Une taille arbitraire ferait rendre n'importe quoi à
// la demande, sans session.
var appIconSizes = map[string]int{"180": 180, "192": 192, "512": 512}

// appIcons : chaque taille n'est rendue qu'une fois par processus.
var appIcons sync.Map // taille (string) -> []byte

const manifestJSON = `{
  "name": "Jarvis",
  "short_name": "Jarvis",
  "lang": "fr",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "background_color": "#faf9f5",
  "theme_color": "#faf9f5",
  "icons": [
    {"src": "/app-icon/192.png", "sizes": "192x192", "type": "image/png", "purpose": "any maskable"},
    {"src": "/app-icon/512.png", "sizes": "512x512", "type": "image/png", "purpose": "any maskable"}
  ]
}
`

func (s *Server) pwaRoutes(r chi.Router) {
	r.Get("/manifest.webmanifest", handleManifest)
	r.Get("/app-icon/{file}", handleAppIcon)
}

func handleManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(manifestJSON))
}

func handleAppIcon(w http.ResponseWriter, r *http.Request) {
	file := chi.URLParam(r, "file")
	name, ok := cutSuffix(file, ".png")
	size, known := appIconSizes[name]
	if !ok || !known {
		http.NotFound(w, r)
		return
	}
	b, err := appIconPNG(name, size)
	if err != nil {
		log.Printf("jarvisapp: icône %s : %v", file, err)
		http.Error(w, "icône indisponible", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(b)
}

func appIconPNG(name string, size int) ([]byte, error) {
	if b, ok := appIcons.Load(name); ok {
		return b.([]byte), nil
	}
	b, err := appicon.PNG(size)
	if err != nil {
		return nil, err
	}
	actual, _ := appIcons.LoadOrStore(name, b)
	return actual.([]byte), nil
}

func cutSuffix(s, suffix string) (string, bool) {
	if len(s) < len(suffix) || s[len(s)-len(suffix):] != suffix {
		return s, false
	}
	return s[:len(s)-len(suffix)], true
}
