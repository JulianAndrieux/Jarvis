package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/accounts"
	"github.com/JulianAndrieux/Jarvis/internal/googleauth"
	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/webguard"
)

// localLoginTTL : durée de validité du lien de secours écrit au démarrage.
// Assez pour ouvrir le journal et cliquer, pas assez pour qu'il traîne.
const localLoginTTL = 15 * time.Minute

// wireAuth : authentification (jalon 45), adresse publique (ticket
// « Version iPhone ») et hôtes acceptés (audit SEC-01). Sans fichier de
// configuration, rien ne change : un seul environnement, aucun écran de
// connexion — c'est ce qui permet de continuer à lancer l'application depuis
// le Dock sans rien préparer. La branche avec authentification ouvre les
// comptes dans MongoDB : pas de test unitaire.
func wireAuth(f *appFlags, uri string, srv *Server) (bool, webguard.Hosts, error) {
	h := f.HTTP
	authCfg, hasAuth, err := accounts.LoadConfig(h.AuthConfig)
	if err != nil {
		return false, webguard.Hosts{}, err
	}
	// Adresse publique : refusée sans authentification, sinon tout appareil
	// qui atteint le proxy entrerait.
	srv.Public, err = checkPublicURL(h.PublicURL, hasAuth)
	if err != nil {
		return false, webguard.Hosts{}, err
	}
	// Hôtes acceptés (audit SEC-01, rebinding DNS) : tout autre reçoit 421.
	hosts, err := hostAllowList(hostConfig{
		AllowedHosts: h.AllowedHosts, Addr: h.Addr, Public: srv.Public,
		Hostname: os.Hostname, InterfaceAddrs: net.InterfaceAddrs, Logf: log.Printf,
	})
	if err != nil {
		return false, webguard.Hosts{}, err
	}
	log.Printf("jarvisapp: hôtes acceptés : localhost, IP de la machine et de Tailscale, %s", strings.Join(hosts.Names(), ", "))
	if !hasAuth {
		log.Printf("jarvisapp: authentification désactivée (%s absent) : un seul environnement, aucun écran de connexion", h.AuthConfig)
		return false, hosts, nil
	}
	if loose, err := accounts.InsecurePermissions(h.AuthConfig); err == nil && loose {
		log.Printf("jarvisapp: ATTENTION — %s est lisible par d'autres utilisateurs : chmod 600 (il contient le secret du client OAuth)", h.AuthConfig)
	}
	accCtx, cancelAcc := context.WithTimeout(context.Background(), 10*time.Second)
	accStore, err := accounts.NewMongoStore(accCtx, uri, f.Mongo.DB, f.Mongo.AccountsPrefix)
	cancelAcc()
	if err != nil {
		return true, hosts, fmt.Errorf("comptes : %w", err)
	}
	mgr := &accounts.Manager{Store: accStore, OwnerEmail: authCfg.OwnerEmail}
	if err := mgr.Bootstrap(context.Background()); err != nil {
		return true, hosts, fmt.Errorf("comptes : %w", err)
	}
	if n, err := mgr.PurgeExpired(context.Background()); err != nil {
		log.Printf("jarvisapp: purge des sessions expirées : %v", err)
	} else if n > 0 {
		log.Printf("jarvisapp: %d session(s) expirée(s) purgée(s)", n)
	}
	srv.Accounts = mgr
	if authCfg.ClientID != "" {
		srv.OAuth = googleauth.Google(authCfg.ClientID, authCfg.ClientSecret, "http://"+loopbackAddr(h.Addr)+"/auth/callback")
		log.Printf("jarvisapp: authentification Google active (%s)", authCfg)
		if srv.Public.Enabled() {
			srv.OAuthPublic = googleauth.Google(authCfg.ClientID, authCfg.ClientSecret, srv.Public.Callback())
		}
	} else {
		log.Printf("jarvisapp: authentification active sans Google (%s) : seul le lien de secours du propriétaire ouvre une session", authCfg)
	}
	if srv.Public.Enabled() {
		log.Printf("jarvisapp: accessible aussi par %s (ajoute %s aux URI de redirection du client OAuth Google)", srv.Public.Origin, srv.Public.Callback())
	}
	// Le lien de secours : se connecter par Google demande Internet, et
	// une panne du fournisseur ne doit pas interdire d'ouvrir une
	// application par ailleurs locale. Écrit ici seulement — donc
	// lisible par qui a accès à la machine.
	token, err := accounts.RandomToken()
	if err != nil {
		return true, hosts, fmt.Errorf("jeton de secours : %w", err)
	}
	srv.LocalLogin = NewLocalLogin(token, time.Now(), localLoginTTL)
	log.Printf("jarvisapp: lien de secours du propriétaire (un seul usage, %s) : %s", localLoginTTL, localLoginURL(h.Addr, token))
	return true, hosts, nil
}

// applyDeployHold (audit SEC-05) pose la retenue des déploiements et rend
// les lignes à journaliser. Posée avant le règlement d'un déploiement, la
// reprise des orphelins et la relève.
func applyDeployHold(m *tickets.Manager, hasAuth bool, home string, autopilot, autoPush bool) []string {
	waived := false
	if home != "" && !hasAuth {
		waived = deployWaived(filepath.Join(home, ".jarvis"))
	}
	m.DeployHold = deployHold(hasAuth, waived)
	var lines []string
	if waived {
		lines = append(lines, deployWaivedLine)
	}
	if line := autopilotStartupLine(autopilot, autoPush, m.DeployHold); line != "" {
		lines = append(lines, line)
	}
	return lines
}

// loopbackAddr : l'adresse d'écoute sous une forme utilisable dans une URI
// de redirection. Google n'accepte http:// que sur l'adresse de boucle
// locale, et refuse "localhost" pour les clients récents : on écrit donc
// toujours 127.0.0.1.
func loopbackAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "localhost" || host == "::" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}
