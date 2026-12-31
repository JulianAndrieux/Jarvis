package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestMonitorServerPlan(t *testing.T) {
	got := monitorServerPlan("mongodb://127.0.0.1", "mongodb+srv://atlas", true, false)
	if len(got) != 2 || got[0].Name != "MongoDB local" || got[0].Role != "en service" || got[0].Cloud ||
		got[1].Name != "Atlas" || got[1].Role != "réplique" || !got[1].Cloud {
		t.Errorf("base locale en service : %+v", got)
	}
	got = monitorServerPlan("mongodb://127.0.0.1", "mongodb+srv://atlas", false, true)
	if len(got) != 2 || got[0].Role != "injoignable au démarrage" || got[1].Role != "repli (en service)" {
		t.Errorf("repli : %+v", got)
	}
	got = monitorServerPlan("", "mongodb+srv://atlas", false, false)
	if len(got) != 1 || got[0].Role != "en service" || !got[0].Cloud {
		t.Errorf("Atlas seul : %+v", got)
	}
	// Une seule base, locale (pas d'Atlas distinct) : pas de doublon.
	got = monitorServerPlan("mongodb://127.0.0.1", "mongodb://127.0.0.1", true, false)
	if len(got) != 1 {
		t.Errorf("même URI : %+v", got)
	}
}

func TestStartMonitoring_Disabled(t *testing.T) {
	p := startMonitoring(context.Background(), monitorConfig{Enabled: false}, nil)
	if p.SysMon != nil || p.Availability != nil || p.DirSizes != nil {
		t.Errorf("supervision désactivée mais démarrée : %+v", p)
	}
}

func TestStartMonitoring_Enabled(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".jarvis", "availability.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := startMonitoring(ctx, monitorConfig{
		Enabled: true, Interval: time.Hour, AvailabilityFile: path,
		Home: home, ModuleDir: home, NvidiaSMI: "none",
	}, nil)
	if p.SysMon == nil || p.Availability == nil || p.DirSizes == nil {
		t.Fatalf("parties manquantes : %+v", p)
	}
	if st := p.Availability.Stats(); st.CurrentSince.IsZero() {
		t.Error("session de disponibilité non ouverte")
	}
	if len(p.Volumes) == 0 {
		t.Error("aucun volume")
	}
}

// Les boucles de la supervision passent par le point d'entrée de l'arrêt
// propre (audit QUA-03) : trois boucles, attendues à l'arrêt.
func TestStartMonitoring_LaunchesLoopsThroughGo(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	calls := 0
	startMonitoring(ctx, monitorConfig{
		Enabled: true, Interval: time.Hour, AvailabilityFile: filepath.Join(home, "availability.json"),
		Home: home, ModuleDir: home, NvidiaSMI: "none",
		Go: func(fn func(context.Context)) {
			mu.Lock()
			calls++
			mu.Unlock()
			go fn(ctx)
		},
	}, nil)
	mu.Lock()
	defer mu.Unlock()
	if calls != 3 {
		t.Errorf("Go appelé %d fois, voulu 3 (disponibilité, échantillonneur, dossiers)", calls)
	}
}
