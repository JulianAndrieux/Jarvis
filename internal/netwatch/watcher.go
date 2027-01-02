package netwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const (
	DefaultInterval = 5 * time.Minute
	probeTimeout    = 3 * time.Minute // le journal de la console est lent
	// blindAfter : lectures ratées de suite avant de prévenir.
	blindAfter = 3
	// wakeEvery : réveil de la boucle, pour suivre vite l'option allumée.
	wakeEvery = 5 * time.Second
	// connectionsEvery : intervalle quand les connexions sont signalées.
	connectionsEvery = time.Minute
)

// savedState : ce qui est déjà connu, gardé d'un redémarrage à l'autre
// (fichier local 0600).
type savedState struct {
	Since   time.Time `json:"since"`   // première lecture réussie
	Devices []string  `json:"devices"` // identifiants déjà vus
	Known   []string  `json:"known"`   // constats en cours, déjà signalés
	// Events : gestes déjà vus dans le journal de la console ; nil : jamais
	// lu, la première lecture sert de référence.
	Events []string `json:"events"`
	// Offline : appareils absents, et depuis quand ; nil : connexions pas
	// encore suivies.
	Offline map[string]time.Time `json:"offline,omitempty"`
	Blocked []Blocked            `json:"blocked,omitempty"`
}

// Status : ce que la page affiche.
type Status struct {
	Snapshot  Snapshot
	Findings  []Finding
	CheckedAt time.Time // dernière lecture réussie (zéro : aucune)
	Err       string    // la dernière lecture a échoué
	Since     time.Time
	Blocked   []Blocked // bloqués depuis Jarvis
}

// Watcher lit le réseau à intervalle régulier et signale les nouveautés. Au
// tout premier passage, l'existant sert de référence : seuls les constats
// urgents sont signalés.
type Watcher struct {
	Prober    Prober
	Interval  time.Duration
	StatePath string // vide : en mémoire seulement
	Login     bool   // Jarvis demande une connexion
	// Enabled : l'option est allumée (nil : toujours). Éteinte, rien n'est lu.
	Enabled func() bool
	// Connections : signaler chaque connexion d'appareil, et lire plus
	// souvent (nil : jamais).
	Connections func() bool
	Blocker     interface {
		Block(ctx context.Context, id string) error
	}
	Notify func(Alert)
	Log    func(string, ...any)
	Now    func() time.Time

	check  sync.Mutex // une lecture à la fois
	state  sync.Mutex // garde loaded, saved et fails ; jamais tenu pendant une lecture
	loaded bool
	saved  savedState
	fails  int

	mu     sync.Mutex
	status Status
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Watcher) logf(f string, a ...any) {
	if w.Log != nil {
		w.Log(f, a...)
	}
}

func (w *Watcher) notify(a Alert) {
	w.logf("netwatch: alerte : %s — %s", a.Title, a.Body)
	if w.Notify != nil {
		w.Notify(a)
	}
}

// Status : le dernier état connu.
func (w *Watcher) Status() Status {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.status
}

// Run surveille jusqu'à l'arrêt.
func (w *Watcher) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(min(wakeEvery, interval))
	defer t.Stop()
	var next time.Time
	for {
		switch on := w.Enabled == nil || w.Enabled(); {
		case !on:
			next = time.Time{}
		case !time.Now().Before(next):
			w.Check(ctx)
			every := interval
			if w.follows() {
				every = min(every, connectionsEvery)
			}
			next = time.Now().Add(every)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Watcher) follows() bool { return w.Connections != nil && w.Connections() }

// Check lit le réseau une fois.
func (w *Watcher) Check(ctx context.Context) error {
	w.check.Lock()
	defer w.check.Unlock()
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	snap, err := w.Prober.Snapshot(pctx)
	if ctx.Err() != nil {
		return ctx.Err() // arrêt de Jarvis, ou page quittée : pas une panne
	}
	w.state.Lock()
	defer w.state.Unlock()
	w.load()
	if err != nil {
		w.fails++
		w.mu.Lock()
		w.status.Err = err.Error()
		w.mu.Unlock()
		w.logf("netwatch: %v", err)
		if w.fails == blindAfter {
			w.notify(Alert{Title: "Jarvis ne voit plus ton réseau Tailscale", Body: fmt.Sprintf("%d lectures ratées de suite : les alertes sont suspendues.", blindAfter)})
		}
		return err
	}
	w.fails = 0
	now := w.now()
	w.saved.Blocked = stillBlocked(w.saved.Blocked, snap.Console)
	findings := Evaluate(withoutWaiting(snap, w.saved.Blocked), w.Login, now)
	first := w.saved.Since.IsZero()
	if first {
		w.saved.Since = now
	}
	var alerts []Alert
	for _, d := range snap.Devices {
		if slices.Contains(w.saved.Devices, d.ID) {
			continue
		}
		w.saved.Devices = append(w.saved.Devices, d.ID)
		if !first {
			alerts = append(alerts, deviceAlert(d))
		}
	}
	if w.follows() {
		for _, d := range w.saved.connections(snap, now) {
			alerts = append(alerts, connectionAlert(d, now))
		}
	} else {
		w.saved.Offline = nil
	}
	// Un constat disparu est oublié : s'il revient, il est signalé.
	var known []string
	for _, f := range findings {
		if f.Level == Info {
			continue
		}
		known = append(known, f.Key)
		if !slices.Contains(w.saved.Known, f.Key) && (!first || f.Level == Critical) {
			alerts = append(alerts, findingAlert(f))
		}
	}
	w.saved.Known = known
	if c := snap.Console; c != nil {
		seen := make([]string, 0, len(c.Events))
		for _, e := range c.Events {
			seen = append(seen, e.ID)
			if e.Sensitive && w.saved.Events != nil && !slices.Contains(w.saved.Events, e.ID) {
				alerts = append(alerts, eventAlert(e))
			}
		}
		w.saved.Events = seen
	}
	w.mu.Lock()
	w.status = Status{Snapshot: snap, Findings: findings, CheckedAt: now, Since: w.saved.Since, Blocked: slices.Clone(w.saved.Blocked)}
	w.mu.Unlock()
	for _, a := range alerts {
		w.notify(a)
	}
	if err := w.save(); err != nil {
		w.logf("%v", err)
	}
	return nil
}

// withoutWaiting : un appareil bloqué depuis Jarvis n'« attend » pas un
// accord. La console est copiée : elle sert encore à la lecture suivante.
func withoutWaiting(s Snapshot, blocked []Blocked) Snapshot {
	if s.Console == nil || len(blocked) == 0 {
		return s
	}
	c := *s.Console
	c.Waiting = nil
	for _, d := range s.Console.Waiting {
		if !slices.ContainsFunc(blocked, func(b Blocked) bool { return b.ID == d.ID }) {
			c.Waiting = append(c.Waiting, d)
		}
	}
	s.Console = &c
	return s
}

func (w *Watcher) load() {
	if w.loaded {
		return
	}
	w.loaded = true
	if w.StatePath == "" {
		return
	}
	data, err := os.ReadFile(w.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(data, &w.saved)
	}
	if err != nil {
		// Repartir d'une référence neuve cacherait un intrus : tout est
		// signalé de nouveau.
		w.saved = savedState{Since: w.now()}
		w.logf("netwatch: état illisible, tout sera signalé de nouveau : %v", err)
	}
}

func (w *Watcher) save() error {
	if w.StatePath == "" {
		return nil
	}
	data, err := json.MarshalIndent(w.saved, "", "  ")
	if err != nil {
		return fmt.Errorf("netwatch: état : %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(w.StatePath), 0o700); err != nil {
		return fmt.Errorf("netwatch: état : %w", err)
	}
	// CreateTemp crée en 0600.
	tmp, err := os.CreateTemp(filepath.Dir(w.StatePath), ".network-watch-*")
	if err != nil {
		return fmt.Errorf("netwatch: état : %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("netwatch: état : %w", err)
	}
	if err := os.Rename(tmp.Name(), w.StatePath); err != nil {
		return fmt.Errorf("netwatch: état : %w", err)
	}
	return nil
}
