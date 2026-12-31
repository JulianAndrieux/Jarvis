package secaudit

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestState_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "security-audit.json")
	if s, err := LoadState(path); err != nil || !reflect.DeepEqual(s, State{}) {
		t.Fatalf("absent = %+v, %v", s, err)
	}
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	want := State{LastCommit: "abc1234", LastAudit: at, LastFull: at, LastTry: at, Summary: "r", Findings: []Finding{{ID: "x", Title: "X", Severity: SevHigh}}, Created: []string{"t1"}, CostUSD: 1.5}
	if err := SaveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("perm = %v", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("fichiers restants : %v", entries)
	}
}

func TestState_UnreadableIsSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(path, []byte("{pas du json"), 0o600)
	if _, err := LoadState(path); err == nil {
		t.Fatal("état illisible accepté")
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Errorf("pas de .bad : %v", err)
	}
	if s, err := LoadState(path); err != nil || !reflect.DeepEqual(s, State{}) {
		t.Errorf("après mise de côté = %+v, %v", s, err)
	}
}

func TestState_EmptyPathIsNoop(t *testing.T) {
	if err := SaveState("", State{LastCommit: "x"}); err != nil {
		t.Error(err)
	}
	if s, err := LoadState(""); err != nil || s.LastCommit != "" {
		t.Errorf("%+v, %v", s, err)
	}
}
