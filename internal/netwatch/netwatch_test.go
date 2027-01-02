package netwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var t0 = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

func healthy() Snapshot {
	return Snapshot{Running: true, State: "Running", Lock: true, AutoUp: true, Devices: []Device{
		{ID: "pc", Name: "pc", Self: true, KeyExpiry: t0.AddDate(0, 6, 0)},
		{ID: "tel", Name: "tel", KeyExpiry: t0.AddDate(0, 6, 0)},
	}}
}

func keys(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Key)
	}
	return out
}

func TestEvaluate(t *testing.T) {
	if got := Evaluate(healthy(), true, t0); len(got) != 0 {
		t.Fatalf("réseau sain : %v", keys(got))
	}
	for name, c := range map[string]struct {
		change func(*Snapshot)
		key    string
		level  Level
	}{
		"arrêté":           {func(s *Snapshot) { s.Running = false }, "stopped", Critical},
		"funnel":           {func(s *Snapshot) { s.Funnel = []string{"pc:443"} }, "funnel:pc:443", Critical},
		"serve":            {func(s *Snapshot) { s.Served = []string{"pc:443"} }, "serve:pc:443", Info},
		"autre compte":     {func(s *Snapshot) { s.Devices[1].Foreign = true }, "foreign:tel", Critical},
		"sans fin":         {func(s *Snapshot) { s.Devices[1].KeyExpiry = time.Time{} }, "no-expiry:tel", Warning},
		"ce PC sans fin":   {func(s *Snapshot) { s.Devices[0].KeyExpiry = time.Time{} }, "no-expiry:pc", Info},
		"bientôt":          {func(s *Snapshot) { s.Devices[1].KeyExpiry = t0.AddDate(0, 0, 3) }, "expiry:tel:2027-01-05", Warning},
		"expiré":           {func(s *Snapshot) { s.Devices[1].KeyExpiry = t0.Add(-time.Hour) }, "expired:tel", Info},
		"réseau ouvert":    {func(s *Snapshot) { s.Devices[0].Routes = []string{"192.168.1.0/24"} }, "route:pc:192.168.1.0/24", Warning},
		"sortie":           {func(s *Snapshot) { s.Devices[0].ExitNode = true }, "exit:pc", Info},
		"sans verrou":      {func(s *Snapshot) { s.Lock = false }, "lock", Warning},
		"approbation":      {func(s *Snapshot) { s.Lock = false; s.Console = &Console{Approval: true, OpenAll: true} }, "policy-open", Warning},
		"console muette":   {func(s *Snapshot) { s.ConsoleErr = "x" }, "console", Warning},
		"sans mise à jour": {func(s *Snapshot) { s.AutoUp = false }, "updates", Warning},
	} {
		s := healthy()
		c.change(&s)
		got := Evaluate(s, true, t0)
		if len(got) != 1 || got[0].Key != c.key || got[0].Level != c.level {
			t.Errorf("%s : %+v", name, got)
		}
	}
	if got := keys(Evaluate(healthy(), false, t0)); !slices.Equal(got, []string{"jarvis-login"}) {
		t.Errorf("sans connexion : %v", got)
	}
	tagged := healthy()
	tagged.Devices[1].KeyExpiry, tagged.Devices[1].Tagged = time.Time{}, true
	if got := Evaluate(tagged, true, t0); len(got) != 0 {
		t.Errorf("appareil de service : %v", keys(got))
	}
	mixed := healthy()
	mixed.Served, mixed.Lock, mixed.Funnel = []string{"a"}, false, []string{"b"}
	if got := Evaluate(mixed, true, t0); got[0].Level != Critical || got[2].Level != Info {
		t.Errorf("ordre : %v", keys(got))
	}
}

type fakeProber struct {
	snap Snapshot
	err  error
}

func (f *fakeProber) Snapshot(context.Context) (Snapshot, error) { return f.snap, f.err }

func newWatcher(t *testing.T, p Prober, path string) (*Watcher, *[]string) {
	t.Helper()
	var got []string
	return &Watcher{Prober: p, StatePath: path, Login: true, Now: func() time.Time { return t0 },
		Notify: func(a Alert) { got = append(got, a.Title) }}, &got
}

func expectAlerts(t *testing.T, when string, got *[]string, want ...string) {
	t.Helper()
	ok := len(*got) == len(want)
	for i := 0; ok && i < len(want); i++ {
		ok = strings.Contains((*got)[i], want[i])
	}
	if !ok {
		t.Errorf("%s : alertes %q, veut %q", when, *got, want)
	}
	*got = nil
}

func TestWatcher_AlertsOnceOnWhatChanges(t *testing.T) {
	path, ctx := filepath.Join(t.TempDir(), "d", "n.json"), context.Background()
	p := &fakeProber{snap: healthy()}
	p.snap.Lock = false
	w, got := newWatcher(t, p, path)
	w.Check(ctx)
	expectAlerts(t, "référence", got)

	p.snap.Devices = append(p.snap.Devices, Device{ID: "x", Name: "inconnu", KeyExpiry: t0.AddDate(0, 6, 0)})
	w.Check(ctx)
	expectAlerts(t, "nouvel appareil", got, "Nouvel appareil")
	w.Check(ctx)
	expectAlerts(t, "déjà signalé", got)

	// Après un redémarrage : rien de neuf, puis un service publié.
	w, got = newWatcher(t, p, path)
	w.Check(ctx)
	expectAlerts(t, "redémarrage", got)
	p.snap.Funnel = []string{"pc:443"}
	w.Check(ctx)
	expectAlerts(t, "funnel", got, "ouvert à tout Internet")
	p.snap.Funnel = nil
	w.Check(ctx)
	p.snap.Funnel = []string{"pc:443"}
	w.Check(ctx)
	expectAlerts(t, "funnel revenu", got, "ouvert à tout Internet")

	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("état : %v %v", st, err)
	}
}

func TestWatcher_FirstPassAlertsOnlyUrgent(t *testing.T) {
	p := &fakeProber{snap: healthy()}
	p.snap.Lock, p.snap.Funnel = false, []string{"pc:443"}
	w, got := newWatcher(t, p, "")
	w.Check(context.Background())
	expectAlerts(t, "premier passage", got, "ouvert à tout Internet")
}

func TestWatcher_UnreadableStateSignalsEverythingAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.json")
	os.WriteFile(path, []byte("{"), 0o600)
	w, got := newWatcher(t, &fakeProber{snap: healthy()}, path)
	w.Check(context.Background())
	expectAlerts(t, "état illisible", got, "Nouvel appareil", "Nouvel appareil")
}

func TestWatcher_SaysWhenBlindAndKeepsLastState(t *testing.T) {
	p := &fakeProber{snap: healthy()}
	w, got := newWatcher(t, p, "")
	ctx := context.Background()
	w.Check(ctx)
	p.err = errors.New("injoignable")
	w.Check(ctx)
	w.Check(ctx)
	expectAlerts(t, "deux échecs", got)
	w.Check(ctx)
	w.Check(ctx)
	expectAlerts(t, "aveugle, une seule fois", got, "ne voit plus")
	if st := w.Status(); st.Err == "" || len(st.Snapshot.Devices) != 2 {
		t.Errorf("état perdu : %+v", st)
	}
	p.err = nil
	w.Check(ctx)
	if w.Status().Err != "" {
		t.Error("erreur gardée après une lecture réussie")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	p.err = context.Canceled
	w.Check(stopped)
	if w.Status().Err != "" {
		t.Error("arrêt compté comme une panne")
	}
}

type countingProber struct{ n atomic.Int32 }

func (c *countingProber) Snapshot(context.Context) (Snapshot, error) {
	c.n.Add(1)
	return healthy(), nil
}

// Option éteinte : rien n'est lu ; allumée : lecture sans redémarrage.
func TestWatcher_RunFollowsTheOption(t *testing.T) {
	var on atomic.Bool
	p := &countingProber{}
	w := &Watcher{Prober: p, Login: true, Interval: 5 * time.Millisecond, Enabled: on.Load}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	time.Sleep(40 * time.Millisecond)
	if n := p.n.Load(); n != 0 {
		t.Errorf("%d lecture(s), option éteinte", n)
	}
	on.Store(true)
	for end := time.Now().Add(5 * time.Second); p.n.Load() < 2; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("aucune lecture, option allumée")
		}
	}
	cancel()
	<-done
}
