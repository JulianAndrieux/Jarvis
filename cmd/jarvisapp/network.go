package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/netwatch"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Onglet Réseau : surveillance de Tailscale en lecture seule
// (option features.Network). Réservé au propriétaire ; sans
// authentification, à Tailscale et à la machine, comme les caméras.

func (s *Server) networkRoutes(r chi.Router) {
	r.Get("/network", s.handleNetwork)
	r.Post("/network/check", s.handleNetworkCheck)
}

func (s *Server) networkOn() bool { return s.Network != nil && s.Features.Enabled(features.Network) }

// withNetworkTab : le lien de l'onglet, seulement s'il est actif.
func (s *Server) withNetworkTab(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.networkOn() && (!s.authEnabled() || scopeOf(r).IsOwner()) {
			r = r.WithContext(templates.WithNetworkTab(r.Context()))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) networkAllowed(w http.ResponseWriter, r *http.Request) bool {
	if !s.networkOn() {
		http.NotFound(w, r)
		return false
	}
	if s.authEnabled() || fromTailnet(r, false) {
		return true
	}
	http.Error(w, "La page Réseau n'est accessible que par Tailscale.", http.StatusForbidden)
	return false
}

func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	if s.networkAllowed(w, r) {
		renderPage(w, r, http.StatusOK, templates.NetworkPage(s.Network.Status()), "network")
	}
}

func (s *Server) handleNetworkCheck(w http.ResponseWriter, r *http.Request) {
	if s.networkAllowed(w, r) {
		s.Network.Check(r.Context()) // l'échec est affiché par la page
		http.Redirect(w, r, "/network", http.StatusSeeOther)
	}
}

// networkNotifier : comme l'agent sécurité, environnement local, réservé au
// propriétaire.
func networkNotifier(n *notify.Service) func(netwatch.Alert) {
	return func(a netwatch.Alert) {
		ctx, cancel := publishCtx()
		defer cancel()
		n.Publish(ctx, tenancy.Local, notify.Event{OwnerOnly: true, Kind: notify.KindNetworkAlert, Title: a.Title, Body: a.Body, Link: "/network"})
	}
}

// defaultNetworkState : ~/.jarvis/network-watch.json.
func defaultNetworkState() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", "network-watch.json")
}

// wireNetwork prépare la surveillance (après wireAuth). Elle ne lit rien
// tant que l'option est éteinte.
func wireNetwork(srv *Server, f networkFlags, n *notify.Service, login bool) *netwatch.Watcher {
	bin := f.Bin
	if bin == "" {
		bin = netwatch.FindBin()
	}
	w := &netwatch.Watcher{Prober: netwatch.CLI{Bin: bin}, Interval: f.Interval, StatePath: f.State, Login: login, Log: log.Printf,
		Enabled: func() bool { return srv.Features.Enabled(features.Network) }}
	if n != nil {
		w.Notify = networkNotifier(n)
	}
	srv.Network = w
	return w
}
