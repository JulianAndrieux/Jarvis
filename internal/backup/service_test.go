package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Set(t time.Time) { c.mu.Lock(); c.now = t; c.mu.Unlock() }

func newService(t *testing.T, now time.Time) (*Service, *FakeDumper, *FakeUploader, *clock) {
	t.Helper()
	c := &clock{now: now}
	d, u := &FakeDumper{}, &FakeUploader{}
	return &Service{Dir: t.TempDir(), Keep: 14, Hour: 22, Dumper: d, Uploader: u, Now: c.Now}, d, u, c
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func TestService_RunOnce_DumpsPrunesUploads(t *testing.T) {
	s, d, u, _ := newService(t, time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	for i := 1; i <= 16; i++ {
		name := filepath.Join(s.Dir, time.Date(2026, 11, i, 22, 0, 0, 0, time.Local).Format("jarvis-2006-01-02-1504.archive.gz"))
		os.WriteFile(name, []byte("old"), 0o600)
	}
	os.WriteFile(filepath.Join(s.Dir, "notes.txt"), []byte("à moi"), 0o600)

	res, err := s.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	want := filepath.Join(s.Dir, "jarvis-2026-12-21-2200.archive.gz")
	if res.Path != want || res.Size == 0 || !res.Uploaded {
		t.Errorf("résultat = %+v", res)
	}
	if len(d.Paths) != 1 || d.Paths[0] != want {
		t.Errorf("dump = %v", d.Paths)
	}
	if len(u.Paths) != 1 || u.Paths[0] != want {
		t.Errorf("envoi = %v", u.Paths)
	}
	files := listDir(t, s.Dir)
	var archives []string
	for _, f := range files {
		if strings.HasSuffix(f, ".archive.gz") {
			archives = append(archives, f)
		}
	}
	if len(archives) != 14 || archives[len(archives)-1] != "jarvis-2026-12-21-2200.archive.gz" || archives[0] != "jarvis-2026-11-04-2200.archive.gz" {
		t.Errorf("archives gardées = %v", archives)
	}
	if !contains(files, "notes.txt") {
		t.Error("fichier étranger supprimé")
	}
	info, err := os.Stat(filepath.Join(s.Dir, "last.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("last.json : %v, %v", info, err)
	}
	st := s.Status()
	if st.LastSuccess == nil || st.LastSuccess.Path != want || st.LastError != "" {
		t.Errorf("statut = %+v", st)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestService_UploadFailureKeepsLocalCopy(t *testing.T) {
	s, _, u, _ := newService(t, time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	u.Err = errors.New("remote introuvable")
	res, err := s.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v (la copie locale a réussi)", err)
	}
	if res.Uploaded || !strings.Contains(res.UploadError, "remote introuvable") {
		t.Errorf("résultat = %+v", res)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Errorf("copie locale absente : %v", err)
	}
	if st := s.Status(); st.LastSuccess == nil || !strings.Contains(st.LastSuccess.UploadError, "remote introuvable") {
		t.Errorf("statut = %+v", st)
	}
}

func TestService_DumpFailure(t *testing.T) {
	s, d, u, c := newService(t, time.Date(2026, 12, 20, 22, 0, 0, 0, time.Local))
	if _, err := s.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.Set(time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	d.Err = errors.New("mongodump: connection refused")
	if _, err := s.RunOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("err = %v", err)
	}
	if len(u.Paths) != 1 {
		t.Errorf("envoyé malgré l'échec : %v", u.Paths)
	}
	// Relu depuis le disque : la dernière réussite et l'échec.
	s2 := &Service{Dir: s.Dir, Hour: 22}
	st := s2.Status()
	if st.LastSuccess == nil || !strings.Contains(st.LastSuccess.Path, "2026-12-20") {
		t.Errorf("dernière réussite perdue : %+v", st)
	}
	if !strings.Contains(st.LastError, "connection refused") || st.LastAttemptAt.Day() != 21 {
		t.Errorf("échec non noté : %+v", st)
	}
}

func TestService_NoUploader(t *testing.T) {
	s, _, _, _ := newService(t, time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	s.Uploader = nil
	res, err := s.RunOnce(context.Background())
	if err != nil || res.Uploaded || res.UploadError != "" {
		t.Errorf("RunOnce = %+v, %v", res, err)
	}
	if st := s.Status(); st.UploadConfigured {
		t.Errorf("statut = %+v", st)
	}
}

// Une sauvegarde ne recouvre jamais une autre (seed au démarrage et créneau
// de 22 h) : la seconde attend la première.
func TestService_RunOnce_NoOverlap(t *testing.T) {
	s, d, _, _ := newService(t, time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	var mu sync.Mutex
	active, maxActive := 0, 0
	d.Hook = func() {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
	}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.RunOnce(context.Background()) }()
	}
	wg.Wait()
	if maxActive != 1 {
		t.Errorf("sauvegardes simultanées : %d", maxActive)
	}
}

// Au démarrage sans sauvegarde du dernier créneau : tout de suite, puis
// attente jusqu'au prochain 22 h.
func TestService_Run_CatchUpThenSchedules(t *testing.T) {
	s, d, _, c := newService(t, time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local))
	waits := make(chan time.Duration, 4)
	fire := make(chan time.Time)
	s.After = func(dur time.Duration) <-chan time.Time { waits <- dur; return fire }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	if w := <-waits; w != 13*time.Hour {
		t.Errorf("attente = %v, want 13h (jusqu'à 22:00)", w)
	}
	if d.Count() != 1 {
		t.Errorf("rattrapage : %d sauvegarde(s)", d.Count())
	}
	c.Set(time.Date(2026, 12, 21, 22, 0, 0, 0, time.Local))
	fire <- c.Now()
	if w := <-waits; w != 24*time.Hour {
		t.Errorf("attente = %v, want 24h", w)
	}
	if d.Count() != 2 {
		t.Errorf("22:00 : %d sauvegarde(s)", d.Count())
	}
	cancel()
	<-done
}

func TestService_Run_NoCatchUpWhenUpToDate(t *testing.T) {
	s, d, _, c := newService(t, time.Date(2026, 12, 20, 22, 0, 0, 0, time.Local))
	s.RunOnce(context.Background())
	c.Set(time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local))
	waits := make(chan time.Duration, 4)
	s.After = func(dur time.Duration) <-chan time.Time { waits <- dur; return make(chan time.Time) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	<-waits
	if d.Count() != 1 {
		t.Errorf("sauvegarde refaite alors qu'à jour : %d", d.Count())
	}
	cancel()
	<-done
}
