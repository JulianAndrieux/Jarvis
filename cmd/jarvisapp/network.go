package main

import (
	"context"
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

// Onglet Réseau : surveillance de Tailscale en lecture seule (option
// features.Network), et blocage d'un appareil (features.NetworkBlock). Réservé au propriétaire ; sans
// authentification, à Tailscale et à la machine, comme les caméras.

func (s *Server) networkRoutes(r chi.Router) {
	r.Get("/network", s.handleNetwork)
	r.Post("/network/check", s.handleNetworkCheck)
	r.Post("/network/block", s.handleNetworkBlock)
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
		s.renderNetwork(w, r, http.StatusOK, "")
	}
}

// networkBlockOn : bloquer demande une connexion — sans elle, n'importe quel
// appareil du réseau pourrait couper les autres.
func (s *Server) networkBlockOn() bool {
	return s.networkOn() && s.authEnabled() && s.Features.Enabled(features.NetworkBlock)
}

func (s *Server) renderNetwork(w http.ResponseWriter, r *http.Request, code int, blockErr string) {
	v := templates.NetworkView{Status: s.Network.Status(), Block: s.networkBlockOn(), BlockErr: blockErr}
	b, ok := s.Network.Blocker.(*netwatch.Blocker)
	v.BlockKey = !ok || b.Ready()
	renderPage(w, r, code, templates.NetworkPage(v), "network")
}

func (s *Server) handleNetworkBlock(w http.ResponseWriter, r *http.Request) {
	if !s.networkAllowed(w, r) {
		return
	}
	if !s.networkBlockOn() {
		http.NotFound(w, r)
		return
	}
	d, err := s.Network.Block(r.Context(), r.PostFormValue("id"))
	if err != nil {
		what := "Blocage impossible"
		if d.Name != "" {
			what = d.Name + " n'est pas bloqué"
		}
		s.renderNetwork(w, r, http.StatusBadGateway, what+" : "+err.Error()+".")
		return
	}
	http.Redirect(w, r, "/network", http.StatusSeeOther)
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

// jarvisFile : un fichier de ~/.jarvis ("" sans dossier personnel).
func jarvisFile(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".jarvis", name)
}

// wireNetwork prépare la surveillance (après wireAuth). Elle ne lit rien
// tant que l'option est éteinte.
func wireNetwork(srv *Server, f networkFlags, n *notify.Service, login bool) *netwatch.Watcher {
	bin := f.Bin
	if bin == "" {
		bin = netwatch.FindBin()
	}
	var prober netwatch.Prober = netwatch.CLI{Bin: bin}
	if cred, ok, err := netwatch.LoadCredentials(f.API); err != nil {
		log.Printf("jarvisapp: console Tailscale non lue : %v", err)
		prober = &netwatch.WithConsole{Local: prober, API: brokenConsole{err}}
	} else if ok {
		prober = &netwatch.WithConsole{Local: prober, API: &netwatch.API{Credentials: cred}, Log: log.Printf}
	}
	w := &netwatch.Watcher{Prober: prober, Interval: f.Interval, StatePath: f.State, Login: login, Log: log.Printf,
		Enabled:     func() bool { return srv.Features.Enabled(features.Network) },
		Connections: func() bool { return srv.Features.Enabled(features.NetworkBlock) },
		Blocker:     &netwatch.Blocker{Path: f.BlockKey}}
	if n != nil {
		w.Notify = networkNotifier(n)
	}
	srv.Network = w
	return w
}

// brokenConsole : clé illisible. La page finit par le dire, au lieu de faire
// comme s'il n'y avait jamais eu de clé.
type brokenConsole struct{ err error }

func (b brokenConsole) Read(context.Context) (*netwatch.Console, error) { return nil, b.err }
