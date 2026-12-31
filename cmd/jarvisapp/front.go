package main

import (
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/internal/publicurl"
	"github.com/JulianAndrieux/Jarvis/internal/webguard"
)

// hostConfig : de quoi construire la liste des hôtes acceptés (audit
// SEC-01). Les fonctions sont injectées pour les tests.
type hostConfig struct {
	AllowedHosts   string // --allowed-hosts, séparés par des virgules
	Addr           string // --addr
	Public         publicurl.URL
	Hostname       func() (string, error)
	InterfaceAddrs func() ([]net.Addr, error)
	Logf           func(string, ...any)
}

// validHostName : un nom ou une IP, éventuellement suivi d'un port — rien
// d'autre (ni schéma, ni chemin, ni joker).
func validHostName(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range strings.ToLower(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == ':', c == '[', c == ']':
		default:
			return false
		}
	}
	return !strings.Contains(s, "//")
}

// hostAllowList assemble la liste : --allowed-hosts, l'hôte de --addr
// (sauf joker), l'hôte de --public-url, le nom de la machine (court et
// complet), les IP des interfaces, et les plages Tailscale. Le bouclage
// et localhost sont toujours acceptés. Une panne de lecture du nom ou des
// interfaces est journalisée, pas fatale.
func hostAllowList(cfg hostConfig) (webguard.Hosts, error) {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var names []string
	for _, raw := range strings.Split(cfg.AllowedHosts, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !validHostName(raw) {
			return webguard.Hosts{}, fmt.Errorf("--allowed-hosts : %q n'est pas un nom d'hôte (ni schéma, ni chemin, ni joker)", raw)
		}
		names = append(names, raw)
	}
	if host, _, err := net.SplitHostPort(cfg.Addr); err == nil && host != "" {
		if ip, err := netip.ParseAddr(host); err != nil || !ip.IsUnspecified() {
			names = append(names, host)
		}
	}
	if cfg.Public.Enabled() {
		names = append(names, cfg.Public.Host)
	}
	if cfg.Hostname != nil {
		if hn, err := cfg.Hostname(); err != nil {
			logf("jarvisapp: nom de la machine illisible (%v) : non ajouté aux hôtes acceptés", err)
		} else if hn != "" {
			names = append(names, hn)
			if short, _, ok := strings.Cut(hn, "."); ok && short != "" {
				names = append(names, short)
			}
		}
	}
	var ips []netip.Addr
	if cfg.InterfaceAddrs != nil {
		addrs, err := cfg.InterfaceAddrs()
		if err != nil {
			logf("jarvisapp: adresses de la machine illisibles (%v) : seuls bouclage et plages Tailscale acceptés", err)
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if addr, ok := netip.AddrFromSlice(ip); ok && !addr.IsUnspecified() {
				ips = append(ips, addr.Unmap())
			}
		}
	}
	return webguard.NewHosts(names, ips, tailnets), nil
}

// mountStatic sert les fichiers embarqués sous /static/.
func mountStatic(mux chi.Router, static fs.FS) {
	mux.Handle("/static/*", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
}

// frontHandler : le handler servi. Le contrôle de l'hôte enveloppe tout,
// filtre Tailscale compris — un hôte inconnu est refusé avant toute autre
// décision.
func (s *Server) frontHandler(mux http.Handler, hosts webguard.Hosts, tailnet bool) http.Handler {
	h := mux
	if tailnet {
		h = tailnetOnly(h, s.authEnabled())
	}
	if hosts.Logf == nil {
		hosts.Logf = log.Printf
	}
	// Les en-têtes de sécurité (audit SEC-02 : anti-encadrement, nosniff,
	// Referrer-Policy) sont posés sur tout, refus 421 compris.
	return webguard.SecurityHeaders(hosts.Middleware(h))
}
