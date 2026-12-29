// Package publicurl décrit l'adresse HTTPS publique par laquelle
// l'application est aussi atteinte — depuis l'iPhone, par exemple — à
// travers un proxy TLS local (Tailscale Serve…).
//
// L'application, elle, continue d'écouter sur 127.0.0.1 : c'est le proxy,
// qui tourne sur la même machine, qui termine le TLS et relaie. Derrière
// lui, r.TLS vaut nil et l'hôte de la requête est l'hôte public : ce paquet
// permet de reconnaître ce cas (cookies Secure, contrôle d'origine,
// adresse de retour de la connexion Google).
package publicurl

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// URL est une adresse publique validée. La valeur zéro est « désactivée ».
type URL struct {
	// Origin : "https://hôte[:port]", sans barre finale, en minuscules.
	Origin string
	// Host : l'hôte avec son port s'il en a un — la forme de r.Host.
	Host string
}

// Parse valide une adresse publique. Vide : désactivée, sans erreur.
// Seule une origine HTTPS est acceptée : pas de chemin, de requête, de
// fragment ni d'identifiants (l'application est servie à la racine).
func Parse(raw string) (URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return URL{}, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return URL{}, fmt.Errorf("adresse publique %q illisible : %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return URL{}, fmt.Errorf("adresse publique %q : https requis (le proxy termine le TLS)", raw)
	}
	if u.User != nil {
		return URL{}, fmt.Errorf("adresse publique %q : pas d'identifiants dans l'adresse", raw)
	}
	if u.Host == "" || u.Hostname() == "" {
		return URL{}, errors.New("adresse publique : hôte manquant")
	}
	if u.Path != "" && u.Path != "/" {
		return URL{}, fmt.Errorf("adresse publique %q : pas de chemin (l'application est servie à la racine)", raw)
	}
	if u.RawQuery != "" || u.ForceQuery {
		return URL{}, fmt.Errorf("adresse publique %q : pas de requête", raw)
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return URL{}, fmt.Errorf("adresse publique %q : pas de fragment", raw)
	}
	host := strings.ToLower(u.Host)
	return URL{Origin: "https://" + host, Host: host}, nil
}

// Enabled : une adresse publique est configurée.
func (u URL) Enabled() bool { return u.Host != "" }

// Matches : host (r.Host) est l'hôte public, sans casse.
//
// Se fier à r.Host n'est sûr que parce que l'application n'écoute que sur
// 127.0.0.1 : seul un processus local — le proxy — peut envoyer cet hôte.
func (u URL) Matches(host string) bool {
	return u.Enabled() && strings.EqualFold(host, u.Host)
}

// Callback : l'adresse de retour de la connexion Google par l'adresse
// publique (à déclarer dans la console Google).
func (u URL) Callback() string {
	if !u.Enabled() {
		return ""
	}
	return u.Origin + "/auth/callback"
}
