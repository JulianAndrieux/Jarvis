// Package netwatch surveille le réseau Tailscale de l'utilisateur, en
// lecture seule : il interroge le client Tailscale de la machine, en déduit
// les points à corriger et signale ce qui change (nouvel appareil, service
// publié sur Internet, protection retirée…).
//
// La surveillance ne modifie jamais Tailscale : seules les commandes de
// readOnlyCommands sont lancées (norme TestCLI_OnlyReadOnlyCommands). Le
// seul geste possible est à part, avec sa propre clé : bloquer un appareil
// (block.go).
package netwatch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Device : un appareil du réseau.
type Device struct {
	ID        string
	Name      string
	OS        string
	Address   string
	Self      bool // la machine de Jarvis
	Online    bool
	LastSeen  time.Time
	Created   time.Time
	KeyExpiry time.Time // zéro : l'accès n'expire jamais
	Expired   bool
	Routes    []string // réseaux auxquels il donne accès
	ExitNode  bool     // proposé comme point de sortie
	Tagged    bool     // appareil de service : sans expiration par nature
	Foreign   bool     // d'un autre compte, ou partagé
}

// Snapshot : l'état du réseau, vu depuis cette machine.
type Snapshot struct {
	Running  bool
	State    string
	Network  string
	Devices  []Device // cette machine d'abord, puis par nom
	Funnel   []string // adresses publiées sur Internet par cette machine
	Served   []string // adresses publiées dans le seul réseau Tailscale
	Lock     bool     // Tailnet Lock
	AutoUp   bool
	SSH      bool   // serveur SSH de Tailscale
	ExitNode string // point de sortie utilisé par cette machine
	Health   []string

	Console    *Console // nil : pas de clé, ou pas encore lue
	ConsoleErr string   // la console ne se lit plus
}

// Prober lit l'état du réseau. Une lecture partielle est une erreur : la
// page ne doit jamais dire « tout va bien » sur une donnée manquante.
type Prober interface {
	Snapshot(ctx context.Context) (Snapshot, error)
}

// Level : la gravité d'un constat.
type Level int

const (
	Info Level = iota
	Warning
	Critical
)

// Label : la gravité en clair.
func (l Level) Label() string {
	switch l {
	case Critical:
		return "Urgent"
	case Warning:
		return "À corriger"
	}
	return "Pour info"
}

// Finding : un constat. Key est stable d'un passage à l'autre : c'est elle
// qui évite de signaler deux fois la même chose.
type Finding struct {
	Key    string
	Level  Level
	Title  string
	Detail string
	Fix    string
}

// ExpirySoon : délai avant lequel une expiration est signalée.
const ExpirySoon = 14 * 24 * time.Hour

// Evaluate déduit les constats, du plus grave au moins grave. loginEnabled :
// Jarvis demande une connexion.
func Evaluate(s Snapshot, loginEnabled bool, now time.Time) []Finding {
	var out []Finding
	add := func(key string, l Level, title, detail, fix string) {
		out = append(out, Finding{Key: key, Level: l, Title: title, Detail: detail, Fix: fix})
	}
	if !s.Running {
		add("stopped", Critical, "Tailscale ne tourne pas sur ce PC", "État : "+s.State+".", "Ouvre Tailscale sur le PC et reconnecte-toi.")
	}
	for _, f := range s.Funnel {
		add("funnel:"+f, Critical, "Un service de ce PC est ouvert à tout Internet", f+" est publié par Tailscale Funnel.", "Si ce n'est pas voulu, lance sur le PC : tailscale funnel reset")
	}
	for _, f := range s.Served {
		add("serve:"+f, Info, "Un service est partagé avec tes appareils", f+", dans ton réseau Tailscale seulement.", "")
	}
	for _, d := range s.Devices {
		if d.Foreign {
			add("foreign:"+d.ID, Critical, d.Name+" n'appartient pas à ton compte", "Cet appareil vient d'un autre compte ou t'a été partagé.", "Si tu ne le connais pas, retire-le dans la console Tailscale.")
		}
		switch {
		case d.Expired || (!d.KeyExpiry.IsZero() && !d.KeyExpiry.After(now)):
			add("expired:"+d.ID, Info, "L'accès de "+d.Name+" a expiré", "Il n'est plus connecté au réseau.", "Reconnecte-le, ou retire-le s'il ne sert plus.")
		case d.KeyExpiry.IsZero() && d.Self:
			// Le faire expirer couperait Jarvis, loin de la maison.
			add("no-expiry:"+d.ID, Info, "L'accès de "+d.Name+" n'expire jamais", "C'est le PC de Jarvis : une expiration te couperait de lui quand tu n'es pas chez toi.", "S'il est volé, retire-le tout de suite dans la console Tailscale.")
		case d.KeyExpiry.IsZero() && !d.Tagged:
			add("no-expiry:"+d.ID, Warning, "L'accès de "+d.Name+" n'expire jamais", "Perdu ou volé, il resterait dans ton réseau jusqu'à ce que tu le retires.", "Console Tailscale › Machines › "+d.Name+" › « Enable key expiry ».")
		case !d.KeyExpiry.IsZero() && d.KeyExpiry.Sub(now) < ExpirySoon:
			add("expiry:"+d.ID+":"+d.KeyExpiry.UTC().Format("2006-01-02"), Warning, "L'accès de "+d.Name+" expire bientôt", "Le "+d.KeyExpiry.Local().Format("02/01/2006")+", il sera déconnecté.", "Reconnecte-toi à Tailscale sur cet appareil.")
		}
		for _, r := range d.Routes {
			add("route:"+d.ID+":"+r, Warning, d.Name+" donne accès à un réseau entier", r+" : les appareils Tailscale autorisés y joignent tout (box, caméras, imprimante…).", "Limite-le dans les règles d'accès, ou retire la route si elle ne sert pas.")
		}
		if d.ExitNode {
			add("exit:"+d.ID, Info, d.Name+" est un point de sortie", "Tes autres appareils peuvent faire passer leur trafic Internet par lui.", "")
		}
	}
	// Approbation ou verrouillage : l'un des deux suffit.
	if s.Running && !s.Lock && (s.Console == nil || !s.Console.Approval) {
		add("lock", Warning, "Un nouvel appareil entre sans ton accord", "Toute personne connectée à ton compte peut ajouter un appareil.", "Console Tailscale › Device management › « Device approval ». Plus strict : « Tailnet Lock », dont il faut garder les codes de secours.")
	}
	if c := s.Console; c != nil {
		if c.OpenAll {
			add("policy-open", Warning, "Tous tes appareils ont accès à tout", "Les règles d'accès ne limitent rien : un appareil compromis atteint tous les autres, et les réseaux qu'ils ouvrent.", "Limite chaque appareil à ce dont il a besoin dans Access controls.")
		}
		for _, n := range c.Waiting {
			add("waiting:"+n.Name, Warning, n.Name+" attend ton accord pour entrer", "", "Accepte-le ou retire-le dans la console Tailscale.")
		}
		for _, n := range c.Outdated {
			add("outdated:"+n, Info, "Tailscale est à mettre à jour sur "+n, "", "")
		}
		for _, p := range c.Pending {
			if p.Route == "" {
				add("pending-exit:"+p.Device, Info, p.Device+" propose de servir de point de sortie", "Tu ne l'as pas accepté : il ne sert à rien pour l'instant.", "Si ce n'est pas voulu, coupe l'option sur cet appareil.")
			} else {
				add("pending-route:"+p.Device+":"+p.Route, Info, p.Device+" propose d'ouvrir un réseau", p.Route+", pas accepté pour l'instant.", "")
			}
		}
	}
	if s.ConsoleErr != "" {
		add("console", Warning, "Jarvis ne lit plus la console Tailscale", s.ConsoleErr+".", "Vérifie la clé en lecture seule de Jarvis dans Trust credentials.")
	}
	if !s.AutoUp {
		add("updates", Warning, "Tailscale ne se met pas à jour tout seul sur ce PC", "", "Lance sur le PC : tailscale set --auto-update")
	}
	if s.SSH {
		add("ssh", Info, "Le serveur SSH de Tailscale est actif sur ce PC", "Les règles d'accès Tailscale décident qui peut ouvrir un terminal.", "")
	}
	if !loginEnabled {
		add("jarvis-login", Warning, "Jarvis s'ouvre sans connexion", "Tout appareil ou programme de ton réseau a tous les droits dans Jarvis.", "Active la connexion Google (voir ta tâche dans « À faire »).")
	}
	for _, h := range s.Health {
		add("health:"+h, Info, "Tailscale signale un problème", h, "")
	}
	slices.SortStableFunc(out, func(a, b Finding) int { return int(b.Level) - int(a.Level) })
	return out
}

// Alert : ce qui part en notification.
type Alert struct {
	Title, Body string
}

func deviceAlert(d Device) Alert {
	body := fmt.Sprintf("%s (%s)", d.Name, d.OS)
	if !d.Created.IsZero() {
		body += ", ajouté le " + d.Created.Local().Format("02/01/2006 à 15:04")
	}
	return Alert{Title: "Nouvel appareil dans ton réseau", Body: body + ". Si ce n'est pas toi, retire-le dans la console Tailscale."}
}

func findingAlert(f Finding) Alert {
	return Alert{Title: f.Title, Body: strings.TrimSpace(f.Detail + " " + f.Fix)}
}

func eventAlert(e Event) Alert {
	return Alert{Title: "Changement dans Tailscale", Body: e.What + ", par " + e.Who + " le " + e.At.Local().Format("02/01 à 15:04") + ". Si ce n'est pas toi, change le mot de passe de ton compte."}
}
