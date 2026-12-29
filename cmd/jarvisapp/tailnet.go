package main

import (
	"net/http"
	"net/netip"
)

// tailnets : les plages d'adresses de Tailscale.
var tailnets = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// fromTailnet : la requête vient de Tailscale ou de la machine elle-même.
// Une requête relayée (X-Forwarded-For) cache son origine réelle : elle
// n'est admise que si l'authentification la protège.
func fromTailnet(r *http.Request, auth bool) bool {
	if r.Header.Get("X-Forwarded-For") != "" && !auth {
		return false
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := ap.Addr().Unmap()
	return ip.IsLoopback() || tailnets[0].Contains(ip) || tailnets[1].Contains(ip)
}

// tailnetOnly refuse tout ce qui vient du réseau local ou d'ailleurs.
func tailnetOnly(next http.Handler, auth bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fromTailnet(r, auth) {
			http.Error(w, "Jarvis n'est accessible que par Tailscale.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
