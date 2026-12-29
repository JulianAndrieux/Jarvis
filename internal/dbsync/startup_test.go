package dbsync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	seeded := &State{SeededAt: time.Now()}
	down := errors.New("connexion refusée")
	cases := []struct {
		name string
		in   Inputs
		want Plan
	}{
		{"pas de base locale configurée : Atlas seul, comme avant",
			Inputs{AtlasOK: true, Sync: true},
			Plan{}},
		{"première mise en service : seed depuis Atlas puis réplication",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasOK: true, Sync: true},
			Plan{UseLocal: true, SeedFromAtlas: true, StartReplication: true}},
		{"déjà initialisée : réplication seule",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasOK: true, Sync: true, State: seeded},
			Plan{UseLocal: true, StartReplication: true}},
		{"déjà initialisée, Atlas injoignable : la réplication rattrapera",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasErr: down, Sync: true, State: seeded},
			Plan{UseLocal: true, StartReplication: true}},
		{"retour après un repli : sauvegarde, seed, marqueur retiré",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasOK: true, Sync: true, State: seeded, Marker: true},
			Plan{UseLocal: true, BackupBeforeSeed: true, SeedFromAtlas: true, RemoveFallbackMarker: true, StartReplication: true}},
		{"retour après un repli, Atlas injoignable : base locale, marqueur gardé, pas de réplication",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasErr: down, Sync: true, State: seeded, Marker: true},
			Plan{UseLocal: true}},
		{"première mise en service sans Atlas : base locale seule",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasErr: down, Sync: true},
			Plan{UseLocal: true}},
		{"base locale injoignable : repli sur Atlas",
			Inputs{LocalConfigured: true, LocalErr: down, AtlasOK: true, Sync: true, State: seeded},
			Plan{WriteFallbackMarker: true}},
		{"réplication désactivée : base locale, rien d'autre",
			Inputs{LocalConfigured: true, LocalOK: true, AtlasOK: true, Sync: false},
			Plan{UseLocal: true}},
		{"réplication désactivée, base locale injoignable : Atlas sans marqueur",
			Inputs{LocalConfigured: true, LocalErr: down, AtlasOK: true, Sync: false},
			Plan{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Decide(c.in)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if got != c.want {
				t.Errorf("Decide = %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestDecide_BothDownNamesBothCauses(t *testing.T) {
	_, err := Decide(Inputs{LocalConfigured: true, LocalErr: errors.New("local mort"), AtlasErr: errors.New("atlas mort"), Sync: true})
	if err == nil || !strings.Contains(err.Error(), "local mort") || !strings.Contains(err.Error(), "atlas mort") {
		t.Errorf("err = %v", err)
	}
	_, err = Decide(Inputs{AtlasErr: errors.New("atlas mort")})
	if err == nil || !strings.Contains(err.Error(), "atlas mort") {
		t.Errorf("sans base locale : err = %v", err)
	}
}

func TestFallbackMarker(t *testing.T) {
	dir := t.TempDir()
	m := FallbackMarker{Path: filepath.Join(dir, "sub", "db-fallback.json")}
	if m.Exists() {
		t.Fatal("marqueur présent avant écriture")
	}
	since := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	if err := m.Write(since, "base locale injoignable"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !m.Exists() {
		t.Fatal("marqueur absent après écriture")
	}
	info, err := os.Stat(m.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	got, err := m.Read()
	if err != nil || !got.Since.Equal(since) || got.Reason != "base locale injoignable" {
		t.Errorf("Read = %+v, %v", got, err)
	}
	// Pas de fichier temporaire laissé à côté.
	entries, _ := os.ReadDir(filepath.Dir(m.Path))
	if len(entries) != 1 {
		t.Errorf("fichiers = %v", entries)
	}
	if err := m.Remove(); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(); err != nil {
		t.Errorf("Remove idempotent : %v", err)
	}
	if m.Exists() {
		t.Error("marqueur toujours là")
	}
}
