package sysmon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Session : une période où Jarvis tournait — de son démarrage à son
// dernier signe de vie.
type Session struct {
	Start time.Time `json:"start"`
	Last  time.Time `json:"last"`
}

// Window : la disponibilité sur une fenêtre de temps.
type Window struct {
	Percent float64
	// Since : début réel de la fenêtre (ramené au premier démarrage connu).
	Since time.Time
	// Covered : l'historique couvre toute la fenêtre demandée.
	Covered bool
}

// Outage : une interruption, entre deux sessions.
type Outage struct{ From, To time.Time }

// Duration : la durée de l'interruption.
func (o Outage) Duration() time.Duration { return o.To.Sub(o.From) }

// sorted : copie triée par démarrage, Last ramené à Start s'il est avant
// (horloge qui recule).
func sorted(sessions []Session) []Session {
	out := append([]Session(nil), sessions...)
	for i := range out {
		if out[i].Last.Before(out[i].Start) {
			out[i].Last = out[i].Start
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

// Availability : part de la fenêtre [now−window, now] pendant laquelle une
// session tournait. Une session couvre [Start, Last+tick] (entre deux
// signes de vie, Jarvis est réputé tourner), bornée à now.
func Availability(sessions []Session, now time.Time, window, tick time.Duration) Window {
	ss := sorted(sessions)
	since := now.Add(-window)
	if len(ss) == 0 {
		return Window{Since: since}
	}
	w := Window{Since: since, Covered: true}
	if ss[0].Start.After(since) {
		w.Since, w.Covered = ss[0].Start, false
	}
	span := now.Sub(w.Since)
	if span <= 0 {
		w.Percent = 100
		return w
	}
	var up time.Duration
	cursor := w.Since
	for _, s := range ss {
		from, to := s.Start, s.Last.Add(tick)
		if to.After(now) {
			to = now
		}
		if from.Before(cursor) {
			from = cursor
		}
		if to.After(from) {
			up += to.Sub(from)
			cursor = to
		}
	}
	w.Percent = 100 * float64(up) / float64(span)
	if w.Percent > 100 {
		w.Percent = 100
	}
	return w
}

// Outages : les trous entre sessions qui touchent [since, …], du plus
// récent au plus ancien. Un trou plus court que tick (redémarrage d'un
// déploiement) n'en est pas un.
func Outages(sessions []Session, since time.Time, tick time.Duration) []Outage {
	ss := sorted(sessions)
	var out []Outage
	end := time.Time{}
	for i, s := range ss {
		if i > 0 && s.Start.After(end) {
			o := Outage{From: end, To: s.Start}
			if o.To.After(since) && o.Duration() > tick {
				if o.From.Before(since) {
					o.From = since
				}
				out = append(out, o)
			}
		}
		if e := s.Last.Add(tick); e.After(end) {
			end = e
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From.After(out[j].From) })
	return out
}

// AvailabilityStats : ce que la page affiche.
type AvailabilityStats struct {
	CurrentSince     time.Time
	Uptime           time.Duration
	Day, Week, Month Window
	Starts30d        int
	Longest          time.Duration
	Recent           []Outage
}

// Stats calcule les indicateurs de disponibilité.
func Stats(sessions []Session, now time.Time, tick time.Duration) AvailabilityStats {
	ss := sorted(sessions)
	var st AvailabilityStats
	if len(ss) > 0 {
		st.CurrentSince = ss[len(ss)-1].Start
		st.Uptime = now.Sub(st.CurrentSince)
	}
	st.Day = Availability(ss, now, 24*time.Hour, tick)
	st.Week = Availability(ss, now, 7*24*time.Hour, tick)
	st.Month = Availability(ss, now, 30*24*time.Hour, tick)
	since := now.Add(-30 * 24 * time.Hour)
	for _, s := range ss {
		if !s.Start.Before(since) {
			st.Starts30d++
		}
	}
	outs := Outages(ss, since, tick)
	for _, o := range outs {
		if o.Duration() > st.Longest {
			st.Longest = o.Duration()
		}
	}
	if len(outs) > 10 {
		outs = outs[:10]
	}
	st.Recent = outs
	return st
}

const (
	// MaxSessions : sessions gardées au plus dans le journal.
	MaxSessions = 1000
	// sessionRetention : une session finie depuis plus longtemps est oubliée.
	sessionRetention = 90 * 24 * time.Hour
)

// Tracker tient le journal des sessions de Jarvis dans un fichier local
// (Path, 0600, écrit de façon atomique). Path vide : en mémoire seulement.
type Tracker struct {
	Path string
	Tick time.Duration
	Now  func() time.Time
	Logf func(format string, args ...any)

	mu       sync.Mutex
	sessions []Session
}

func (t *Tracker) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

func (t *Tracker) tick() time.Duration {
	if t.Tick > 0 {
		return t.Tick
	}
	return time.Minute
}

func (t *Tracker) logf(format string, args ...any) {
	if t.Logf != nil {
		t.Logf(format, args...)
	}
}

// load relit le fichier ; illisible, il est mis de côté en .bad.
func (t *Tracker) load() {
	if t.Path == "" {
		return
	}
	b, err := os.ReadFile(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var sessions []Session
	if err == nil {
		err = json.Unmarshal(b, &sessions)
	}
	if err != nil {
		bad := t.Path + ".bad"
		if rerr := os.Rename(t.Path, bad); rerr != nil {
			t.logf("disponibilité : journal %s illisible (%v), non déplacé : %v", t.Path, err, rerr)
		} else {
			t.logf("disponibilité : journal %s illisible (%v), gardé en %s ; l'historique repart de zéro", t.Path, err, bad)
		}
		return
	}
	t.sessions = sessions
}

// Start ouvre une nouvelle session (au démarrage de Jarvis).
func (t *Tracker) Start() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sessions == nil {
		t.load()
	}
	now := t.now()
	t.sessions = append(t.sessions, Session{Start: now, Last: now})
	t.prune(now)
	return t.save()
}

// Touch note un signe de vie de la session courante.
func (t *Tracker) Touch() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.sessions) == 0 {
		return
	}
	cur := &t.sessions[len(t.sessions)-1]
	cur.Last = t.now()
	if cur.Last.Before(cur.Start) {
		cur.Last = cur.Start
	}
	if err := t.save(); err != nil {
		t.logf("disponibilité : %v", err)
	}
}

// Run note un signe de vie à chaque tick, jusqu'à l'annulation.
func (t *Tracker) Run(ctx context.Context) {
	tk := time.NewTicker(t.tick())
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			t.Touch()
		}
	}
}

// Sessions : copie du journal.
func (t *Tracker) Sessions() []Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Session(nil), t.sessions...)
}

// Stats : les indicateurs de disponibilité à l'instant présent.
func (t *Tracker) Stats() AvailabilityStats {
	return Stats(t.Sessions(), t.now(), t.tick())
}

func (t *Tracker) prune(now time.Time) {
	kept := t.sessions[:0]
	for i, s := range t.sessions {
		if i == len(t.sessions)-1 || now.Sub(s.Last) <= sessionRetention {
			kept = append(kept, s)
		}
	}
	if len(kept) > MaxSessions {
		kept = kept[len(kept)-MaxSessions:]
	}
	t.sessions = append([]Session(nil), kept...)
}

// save écrit le journal (fichier temporaire puis renommage).
func (t *Tracker) save() error {
	if t.Path == "" {
		return nil
	}
	b, err := json.Marshal(t.sessions)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.Path), 0o700); err != nil {
		return fmt.Errorf("disponibilité : %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(t.Path), ".availability-*")
	if err != nil {
		return fmt.Errorf("disponibilité : %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("disponibilité : %w", err)
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("disponibilité : %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("disponibilité : %w", err)
	}
	if err := os.Rename(tmp.Name(), t.Path); err != nil {
		return fmt.Errorf("disponibilité : %w", err)
	}
	return nil
}
