package main

import (
	"log"
	"net/http"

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

// camerasAllowed : avec l'authentification, la session suffit (withScope l'a
// déjà exigée). Sans elle, Tailscale et la machine elle-même seulement, même
// si --tailnet-only est coupé pour le reste de l'application.
func (s *Server) camerasAllowed(w http.ResponseWriter, r *http.Request) bool {
	if s.Cameras == nil {
		http.NotFound(w, r)
		return false
	}
	if s.authEnabled() || fromTailnet(r, false) {
		return true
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
