package netwatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Blocked : un appareil coupé du réseau depuis Jarvis.
type Blocked struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

// blockScope : le seul droit accepté pour la clé de blocage. Tailscale n'en
// propose pas de plus étroit.
const blockScope = "devices:core"

// Erreurs de blocage, affichées telles quelles.
var (
	ErrNoBlockKey  = errors.New("la clé de blocage n'est pas installée")
	ErrBlockScope  = errors.New("la clé de blocage doit avoir le seul droit « Devices › Core » en écriture")
	ErrBlockSelf   = errors.New("ce PC fait tourner Jarvis : il ne se bloque pas lui-même")
	ErrBlockAbsent = errors.New("cet appareil n'est pas dans la dernière lecture du réseau")
	ErrNotBlocked  = errors.New("Tailscale n'a pas confirmé le blocage")
)

// Blocker coupe un appareil du réseau, et rien d'autre : il ne sait ni en
// accepter un, ni en supprimer, ni changer une règle (norme
// TestBlocker_OnlyCloses). Rétablir un appareil se fait dans la console
// Tailscale : un intrus dans Jarvis ne doit pas pouvoir rouvrir.
type Blocker struct {
	Path   string // clé OAuth, relue à chaque geste : pas de redémarrage
	Base   string // vide : https://api.tailscale.com
	Client *http.Client
}

// Ready : une clé est installée (elle n'est vérifiée qu'à l'usage).
func (b *Blocker) Ready() bool {
	if b == nil {
		return false
	}
	_, ok, err := LoadCredentials(b.Path)
	return ok || err != nil
}

// Block retire à l'appareil son droit d'entrer, puis relit son état.
func (b *Blocker) Block(ctx context.Context, id string) error {
	cred, ok, err := LoadCredentials(b.Path)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoBlockKey
	}
	a := &API{Credentials: cred, Base: b.Base, Client: b.Client, allow: func(scopes []string) error {
		if len(scopes) != 1 || scopes[0] != blockScope {
			return ErrBlockScope
		}
		return nil
	}}
	tok, err := a.auth(ctx)
	if err != nil {
		return err
	}
	device := a.base() + "/device/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, device+"/authorized", strings.NewReader(`{"authorized":false}`))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	if err := a.do(req, nil); err != nil {
		return err
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, device, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	var d apiDevice
	if err := a.do(req, &d); err != nil {
		return fmt.Errorf("%w : %w", ErrNotBlocked, err)
	}
	if d.Authorized == nil || *d.Authorized {
		return ErrNotBlocked
	}
	return nil
}

// Block coupe un appareil du réseau et s'en souvient.
func (w *Watcher) Block(ctx context.Context, id string) (Device, error) {
	var dev Device
	for _, d := range w.Status().Snapshot.Devices {
		if d.ID == id && id != "" {
			dev = d
		}
	}
	switch {
	case dev.ID == "":
		return dev, ErrBlockAbsent
	case dev.Self:
		return dev, ErrBlockSelf
	case w.Blocker == nil:
		return dev, ErrNoBlockKey
	}
	if err := w.Blocker.Block(ctx, id); err != nil {
		w.logf("netwatch: blocage de %s : %v", dev.Name, err)
		return dev, err
	}
	w.logf("netwatch: %s bloqué depuis Jarvis", dev.Name)
	w.state.Lock()
	defer w.state.Unlock()
	w.load()
	w.saved.Blocked = append(withoutBlocked(w.saved.Blocked, id), Blocked{ID: id, Name: dev.Name, At: w.now()})
	w.mu.Lock()
	w.status.Blocked = append([]Blocked(nil), w.saved.Blocked...)
	w.mu.Unlock()
	if err := w.save(); err != nil {
		w.logf("%v", err)
	}
	return dev, nil
}

func withoutBlocked(l []Blocked, id string) []Blocked {
	var out []Blocked
	for _, b := range l {
		if b.ID != id {
			out = append(out, b)
		}
	}
	return out
}

// stillBlocked retire les appareils rétablis ou supprimés dans la console,
// lue après leur blocage.
func stillBlocked(l []Blocked, c *Console) []Blocked {
	var out []Blocked
	for _, b := range l {
		if c == nil || !c.At.After(b.At) || c.waits(b.ID) {
			out = append(out, b)
		}
	}
	return out
}

// offlineMin : absence minimale avant qu'un retour compte comme une
// connexion ; en dessous, c'est une coupure de réseau.
const offlineMin = 2 * time.Minute

// connections rend les appareils revenus depuis le dernier passage et tient
// à jour les absents. Le premier passage sert de référence.
func (s *savedState) connections(snap Snapshot, now time.Time) []Device {
	if !snap.Running {
		return nil // tout paraît absent : ce PC est coupé, pas les autres
	}
	if s.Offline == nil {
		s.Offline = map[string]time.Time{}
	}
	var back []Device
	online := map[string]bool{}
	for _, d := range snap.Devices {
		if d.Self || d.Online {
			online[d.ID] = true
		}
		since, was := s.Offline[d.ID]
		if d.Online && !d.Self && was {
			delete(s.Offline, d.ID)
			if now.Sub(since) >= offlineMin {
				back = append(back, d)
			}
		}
	}
	for _, id := range s.Devices {
		if _, was := s.Offline[id]; !was && !online[id] {
			s.Offline[id] = now
		}
	}
	return back
}

func connectionAlert(d Device, now time.Time) Alert {
	return Alert{Title: d.Name + " vient de se connecter",
		Body: "Vu le " + now.Local().Format("02/01 à 15:04") + " dans ton réseau Tailscale. Si ce n'est pas toi, bloque-le dans l'onglet Réseau."}
}
