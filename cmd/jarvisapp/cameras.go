package main

import (
	"log"
	"net/http"
	"net/netip"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
)

func (s *Server) cameraRoutes(r chi.Router) {
	r.Get("/cameras", s.handleCameras)
	r.Get("/cameras/{name}/{file}", func(w http.ResponseWriter, r *http.Request) {
		s.serveCamera(w, r, chi.URLParam(r, "file"))
	})
	r.Get("/cameras/{name}/hls/{file}", func(w http.ResponseWriter, r *http.Request) {
		s.serveCamera(w, r, "hls/"+chi.URLParam(r, "file"))
	})
}

// tailnets : les plages d'adresses de Tailscale.
var tailnets = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// camerasAllowed : avec l'authentification, la session suffit (withScope l'a
// déjà exigée). Sans elle, l'application répond à tout le réseau local : les
// caméras, elles, ne répondent qu'à Tailscale et à la machine elle-même, et
// jamais à une requête relayée, dont l'origine réelle est inconnue.
func (s *Server) camerasAllowed(w http.ResponseWriter, r *http.Request) bool {
	if s.Cameras == nil {
		http.NotFound(w, r)
		return false
	}
	if s.authEnabled() {
		return true
	}
	if r.Header.Get("X-Forwarded-For") == "" {
		if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
			ip := ap.Addr().Unmap()
			if ip.IsLoopback() || tailnets[0].Contains(ip) || tailnets[1].Contains(ip) {
				return true
			}
		}
	}
	http.Error(w, "Les caméras ne sont accessibles que par Tailscale.", http.StatusForbidden)
	return false
}

func (s *Server) handleCameras(w http.ResponseWriter, r *http.Request) {
	if !s.camerasAllowed(w, r) {
		return
	}
	v := templates.CamerasView{}
	cams, err := s.Cameras.List(r.Context())
	if err != nil {
		log.Printf("jarvisapp: %v", err)
		v.Error = "Le service des caméras (go2rtc) ne répond pas."
	}
	v.Cameras = cams
	renderPage(w, r, http.StatusOK, templates.CamerasPage(v), "cameras")
}

func (s *Server) serveCamera(w http.ResponseWriter, r *http.Request, file string) {
	if s.camerasAllowed(w, r) {
		s.Cameras.ServeMedia(w, r, chi.URLParam(r, "name"), file)
	}
}
