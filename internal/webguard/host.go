package webguard

// Contrôle de l'en-tête Host (audit SEC-01, rebinding DNS).
//
// Pourquoi : une page web dont le nom de domaine se met à résoudre vers
// 127.0.0.1 devient, pour le navigateur, de même origine que Jarvis —
// Sec-Fetch-Site vaut same-origin, Origin égale r.Host, et le filtre
// « Tailscale seulement » voit une connexion de la machine. Seul l'hôte
// demandé trahit l'attaque : c'est le nom de l'attaquant.
//
// La règle :
//   - un hôte écrit comme une adresse IP n'est pas rebindable (une page
//     servie depuis l'IP de l'attaquant envoie ses requêtes à cette IP) :
//     sont acceptés le bouclage, les adresses de la machine et les plages
//     Tailscale ;
//   - un nom n'est accepté que s'il est dans la liste (localhost, adresse
//     publique, nom de la machine, --allowed-hosts) ;
//   - le port est ignoré : le risque tient au nom, pas au port (l'essai à
//     blanc et la relecture visuelle tournent sur des ports libres).
//
// Le middleware est monté avant tous les autres : un hôte inconnu reçoit
// 421 Misdirected Request avant même le filtre Tailscale.

import (
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
)

// Hosts est la liste blanche des hôtes acceptés.
type Hosts struct {
	names    map[string]bool
	ips      map[netip.Addr]bool
	prefixes []netip.Prefix
	// Logf journalise chaque refus (nil : rien).
	Logf func(string, ...any)
}

// NewHosts construit la liste. Les noms sont normalisés (casse, point
// final, port retiré) ; un « nom » qui est une adresse IP rejoint les IP ;
// une entrée vide ou illisible est ignorée.
func NewHosts(names []string, ips []netip.Addr, prefixes []netip.Prefix) Hosts {
	h := Hosts{names: map[string]bool{}, ips: map[netip.Addr]bool{}, prefixes: append([]netip.Prefix(nil), prefixes...)}
	for _, n := range names {
		host, ok := normalizeHost(strings.TrimSpace(n))
		if !ok {
			continue
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			h.ips[ip.Unmap()] = true
			continue
		}
		h.names[host] = true
	}
	for _, ip := range ips {
		if ip.IsValid() {
			h.ips[ip.Unmap()] = true
		}
	}
	return h
}

// normalizeHost : l'hôte de r.Host, sans port ni crochets, en minuscules,
// sans point final. ok=false si vide ou s'il contient un caractère qui
// n'a rien à faire dans un nom ou une adresse.
func normalizeHost(raw string) (string, bool) {
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		host = raw[1 : len(raw)-1]
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return "", false
	}
	for _, c := range host {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '-', c == ':', c == '%':
		default:
			return "", false
		}
	}
	return host, true
}

// Allowed : l'hôte demandé (r.Host, port compris ou non) est accepté.
func (h Hosts) Allowed(raw string) bool {
	host, ok := normalizeHost(raw)
	if !ok {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return false
		}
		ip = ip.Unmap()
		if ip.IsLoopback() || h.ips[ip] {
			return true
		}
		for _, p := range h.prefixes {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	if strings.Contains(host, ":") || strings.Contains(host, "%") {
		return false
	}
	return host == "localhost" || h.names[host]
}

// Names : les noms acceptés en plus de localhost, triés (journal de
// démarrage).
func (h Hosts) Names() []string {
	out := make([]string, 0, len(h.names))
	for n := range h.names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Middleware répond 421 à toute requête dont l'hôte n'est pas accepté.
func (h Hosts) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.Allowed(r.Host) {
			if h.Logf != nil {
				h.Logf("webguard: hôte refusé %q pour %s %s", r.Host, r.Method, r.URL.Path)
			}
			http.Error(w, "Hôte inconnu de Jarvis (protection contre le rebinding DNS). Si c'est bien l'adresse de Jarvis, ajoute-la à --allowed-hosts.", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}
