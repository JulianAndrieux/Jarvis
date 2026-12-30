package sysmon

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func TestAvailability_Continuous(t *testing.T) {
	now := t0.Add(48 * time.Hour)
	w := Availability([]Session{{Start: t0, Last: now}}, now, 24*time.Hour, time.Minute)
	if w.Percent != 100 || !w.Covered {
		t.Errorf("fenêtre = %+v", w)
	}
}

func TestAvailability_OneHourGap(t *testing.T) {
	now := t0.Add(48 * time.Hour)
	sessions := []Session{
		{Start: t0, Last: now.Add(-12*time.Hour - time.Minute)},
		{Start: now.Add(-11 * time.Hour), Last: now},
	}
	w := Availability(sessions, now, 24*time.Hour, time.Minute)
	if math.Abs(w.Percent-95.8333) > 0.01 {
		t.Errorf("disponibilité = %.4f, veut 95,83", w.Percent)
	}
}

func TestAvailability_ShortHistory(t *testing.T) {
	now := t0.Add(2 * time.Hour)
	sessions := []Session{{Start: t0, Last: t0.Add(time.Hour)}, {Start: t0.Add(90 * time.Minute), Last: now}}
	w := Availability(sessions, now, 24*time.Hour, 0)
	if w.Covered {
		t.Error("historique de 2 h marqué couvrant 24 h")
	}
	if !w.Since.Equal(t0) {
		t.Errorf("depuis = %v", w.Since)
	}
	if math.Abs(w.Percent-75) > 0.01 {
		t.Errorf("disponibilité = %.2f, veut 75 (sur 2 h)", w.Percent)
	}
	if w := Availability(nil, now, time.Hour, 0); w.Percent != 0 || w.Covered {
		t.Errorf("sans historique : %+v", w)
	}
}

func TestOutagesAndStats(t *testing.T) {
	now := t0.Add(40 * 24 * time.Hour)
	sessions := []Session{
		// Démarrée avant les 30 j, enchaînée sans trou avec la suivante.
		{Start: t0, Last: now.Add(-20*24*time.Hour - 30*time.Second)},
		{Start: now.Add(-20 * 24 * time.Hour), Last: now.Add(-10 * 24 * time.Hour)},
		// Redémarrage d'un déploiement : 30 s de trou, plus court que le tick.
		{Start: now.Add(-10*24*time.Hour + 30*time.Second), Last: now.Add(-2 * time.Hour)},
		{Start: now.Add(-time.Hour), Last: now},
	}
	outs := Outages(sessions, now.Add(-30*24*time.Hour), time.Minute)
	if len(outs) != 1 {
		t.Fatalf("interruptions = %+v", outs)
	}
	st := Stats(sessions, now, time.Minute)
	if st.Starts30d != 3 {
		t.Errorf("démarrages = %d, veut 3", st.Starts30d)
	}
	if st.Longest < 59*time.Minute || st.Longest > time.Hour {
		t.Errorf("plus longue = %s", st.Longest)
	}
	if !st.CurrentSince.Equal(now.Add(-time.Hour)) || st.Uptime != time.Hour {
		t.Errorf("session courante : %v %s", st.CurrentSince, st.Uptime)
	}
	if len(st.Recent) != 1 {
		t.Errorf("récentes = %+v", st.Recent)
	}
	if !st.Month.Covered || st.Month.Percent >= 100 {
		t.Errorf("mois = %+v", st.Month)
	}
}

func TestTracker_PersistsAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "availability.json")
	clock := t0
	now := func() time.Time { return clock }
	a := &Tracker{Path: path, Tick: time.Minute, Now: now}
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("droits = %v, veut 0600", info.Mode().Perm())
	}
	clock = t0.Add(time.Hour)
	a.Touch()
	clock = t0.Add(2 * time.Hour)
	b := &Tracker{Path: path, Tick: time.Minute, Now: now}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	st := b.Stats()
	if len(st.Recent) != 1 || st.Recent[0].To.Sub(st.Recent[0].From) < 58*time.Minute {
		t.Errorf("trou non vu : %+v", st.Recent)
	}
	if st.Starts30d != 2 {
		t.Errorf("démarrages = %d", st.Starts30d)
	}
}

func TestTracker_Prunes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	clock := t0
	tr := &Tracker{Path: path, Tick: time.Minute, Now: func() time.Time { return clock }}
	if err := tr.Start(); err != nil {
		t.Fatal(err)
	}
	clock = t0.Add(100 * 24 * time.Hour)
	if err := tr.Start(); err != nil {
		t.Fatal(err)
	}
	if n := len(tr.Sessions()); n != 1 {
		t.Errorf("sessions de plus de 90 j gardées : %d", n)
	}
	for i := 0; i < 1100; i++ {
		clock = clock.Add(time.Hour)
		if err := tr.Start(); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tr.Sessions()); n != MaxSessions {
		t.Errorf("sessions = %d, veut %d", n, MaxSessions)
	}
}

func TestTracker_CorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	if err := os.WriteFile(path, []byte("{pas du json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged []string
	tr := &Tracker{Path: path, Tick: time.Minute, Now: func() time.Time { return t0 },
		Logf: func(f string, a ...any) { logged = append(logged, f) }}
	if err := tr.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Errorf("fichier corrompu non gardé : %v", err)
	}
	if len(logged) == 0 || !strings.Contains(strings.Join(logged, " "), "illisible") {
		t.Errorf("non journalisé : %v", logged)
	}
	if len(tr.Sessions()) != 1 {
		t.Errorf("sessions = %+v", tr.Sessions())
	}
}

func TestTracker_MemoryOnly(t *testing.T) {
	dir := t.TempDir()
	tr := &Tracker{Tick: time.Minute, Now: func() time.Time { return t0 }}
	if err := tr.Start(); err != nil {
		t.Fatal(err)
	}
	tr.Touch()
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Error("fichier écrit sans chemin")
	}
	if len(tr.Sessions()) != 1 {
		t.Error("session non gardée en mémoire")
	}
}

func TestTracker_ClockGoingBackwards(t *testing.T) {
	clock := t0
	tr := &Tracker{Tick: time.Minute, Now: func() time.Time { return clock }}
	if err := tr.Start(); err != nil {
		t.Fatal(err)
	}
	clock = t0.Add(-time.Hour)
	tr.Touch()
	s := tr.Sessions()[0]
	if s.Last.Before(s.Start) {
		t.Errorf("Last avant Start : %+v", s)
	}
}
