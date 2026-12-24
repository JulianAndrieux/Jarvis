package dbsync

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

// fakeStream : un flux qui rend ses événements puis attend (comme un vrai
// change stream) jusqu'à l'annulation du contexte, ou finit sur err.
type fakeStream struct {
	events  []bson.Raw
	i       int
	err     error // rendu après le dernier événement, à la place d'attendre
	start   bson.Raw
	current bson.Raw
	closed  bool
}

func (s *fakeStream) Next(ctx context.Context) bool {
	if s.i < len(s.events) {
		s.current = s.events[s.i]
		s.i++
		return true
	}
	if s.err != nil {
		return false
	}
	<-ctx.Done()
	return false
}
func (s *fakeStream) Current() bson.Raw { return s.current }
func (s *fakeStream) Err() error {
	if s.i >= len(s.events) && s.err != nil {
		return s.err
	}
	return nil
}
func (s *fakeStream) ResumeToken() bson.Raw {
	if s.current != nil {
		return bson.Raw(s.current.Lookup("_id").Value)
	}
	return s.start
}
func (s *fakeStream) Close(context.Context) error { s.closed = true; return nil }

// fakeOpener rend ses flux dans l'ordre ; au-delà, un flux vide qui attend.
type fakeOpener struct {
	mu      sync.Mutex
	streams []*fakeStream
	errs    []error // erreur rendue par l'ouverture i (nil : le flux i)
	opened  []bson.Raw
}

func (o *fakeOpener) Open(ctx context.Context, resume bson.Raw) (Stream, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(o.opened)
	o.opened = append(o.opened, resume)
	if n < len(o.errs) && o.errs[n] != nil {
		return nil, o.errs[n]
	}
	if n < len(o.streams) {
		return o.streams[n], nil
	}
	return &fakeStream{}, nil
}

func (o *fakeOpener) openedWith() []bson.Raw {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]bson.Raw(nil), o.opened...)
}

// flakyTarget échoue n fois avant de laisser passer.
type flakyTarget struct {
	*FakeTarget
	mu    sync.Mutex
	fails int
	calls int
}

func (f *flakyTarget) Replace(ctx context.Context, coll string, id bson.RawValue, doc bson.Raw) error {
	f.mu.Lock()
	f.calls++
	fail := f.fails > 0
	if fail {
		f.fails--
	}
	f.mu.Unlock()
	if fail {
		return errors.New("Atlas injoignable")
	}
	return f.FakeTarget.Replace(ctx, coll, id, doc)
}

func insertEvent(t *testing.T, coll, id string, v int) bson.Raw {
	t.Helper()
	raw, err := bson.Marshal(bson.D{
		{Key: "_id", Value: bson.D{{Key: "_data", Value: coll + "/" + id + "/" + string(rune('0'+v))}}},
		{Key: "operationType", Value: "insert"},
		{Key: "ns", Value: bson.D{{Key: "db", Value: "jarvis"}, {Key: "coll", Value: coll}}},
		{Key: "documentKey", Value: bson.D{{Key: "_id", Value: id}}},
		{Key: "fullDocument", Value: bson.D{{Key: "_id", Value: id}, {Key: "v", Value: v}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func tokenOf(raw bson.Raw) bson.Raw { return bson.Raw(raw.Lookup("_id").Value) }

// runUntil lance r.Run et l'arrête quand cond est vraie (ou au bout de 5 s).
func runUntil(t *testing.T, r *Replicator, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatalf("condition jamais atteinte ; statut %+v", r.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil à l'annulation", err)
	}
}

func noWait(int) time.Duration { return 0 }

func TestReplicator_AppliesInOrderAndSavesToken(t *testing.T) {
	evs := []bson.Raw{insertEvent(t, "jobs", "a", 1), insertEvent(t, "jobs", "a", 2), insertEvent(t, "notes", "n", 3)}
	target := NewFakeTarget()
	state := &FakeStateStore{}
	r := &Replicator{Opener: &fakeOpener{streams: []*fakeStream{{events: evs}}}, Target: target, State: state, Backoff: noWait}
	runUntil(t, r, func() bool { return r.Status().Applied == 3 })
	if d := target.Doc("jobs", "a"); d == nil || d.Lookup("v").Int32() != 2 {
		t.Errorf("jobs/a = %v, want v=2 (ordre)", d)
	}
	st, _ := state.Load(context.Background())
	if st == nil || !bytes.Equal(st.ResumeToken, tokenOf(evs[2])) {
		t.Errorf("jeton enregistré = %v, want celui du 3e", st)
	}
	if st.Applied != 3 || st.LastAppliedAt.IsZero() {
		t.Errorf("état = %+v", st)
	}
}

func TestReplicator_ResumesFromSavedToken(t *testing.T) {
	token, _ := bson.Marshal(bson.D{{Key: "_data", Value: "saved"}})
	state := &FakeStateStore{}
	state.Save(context.Background(), State{ResumeToken: token})
	op := &fakeOpener{}
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: state, Backoff: noWait}
	runUntil(t, r, func() bool { return len(op.openedWith()) > 0 })
	if got := op.openedWith()[0]; !bytes.Equal(got, token) {
		t.Errorf("ouvert avec %v, want %v", got, token)
	}
}

func TestReplicator_TargetErrorRetriesWithoutAdvancing(t *testing.T) {
	ev := insertEvent(t, "jobs", "a", 1)
	target := &flakyTarget{FakeTarget: NewFakeTarget(), fails: 2}
	state := &FakeStateStore{}
	var mu sync.Mutex
	var waits []int
	var sawError bool
	r := &Replicator{Opener: &fakeOpener{streams: []*fakeStream{{events: []bson.Raw{ev}}}}, Target: target, State: state,
		Backoff: func(n int) time.Duration {
			mu.Lock()
			waits = append(waits, n)
			mu.Unlock()
			return 0
		}}
	r.onRetry = func() {
		if st, _ := state.Load(context.Background()); st != nil {
			t.Error("jeton enregistré avant le succès")
		}
		if r.Status().LastError != "" {
			sawError = true
		}
	}
	runUntil(t, r, func() bool { return r.Status().Applied == 1 })
	if target.calls != 3 {
		t.Errorf("appels = %d, want 3", target.calls)
	}
	if target.Len("jobs") != 1 {
		t.Errorf("appliqué %d fois", target.Len("jobs"))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(waits) != 2 || waits[0] != 1 || waits[1] != 2 {
		t.Errorf("attentes = %v, want [1 2]", waits)
	}
	if !sawError {
		t.Error("LastError jamais renseignée pendant les échecs")
	}
	if r.Status().LastError != "" {
		t.Errorf("LastError = %q après le succès", r.Status().LastError)
	}
}

func TestBackoff(t *testing.T) {
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 3: 4 * time.Second, 9: 256 * time.Second, 10: 5 * time.Minute, 50: 5 * time.Minute} {
		if got := DefaultBackoff(n); got != want {
			t.Errorf("DefaultBackoff(%d) = %v, want %v", n, got, want)
		}
	}
}

// Historique du flux perdu (oplog dépassé) : jeton pris avant, convergence
// complète local → Atlas, puis reprise depuis ce jeton.
func TestReplicator_HistoryLost_FullResync(t *testing.T) {
	saved, _ := bson.Marshal(bson.D{{Key: "_data", Value: "old"}})
	before, _ := bson.Marshal(bson.D{{Key: "_data", Value: "before-mirror"}})
	state := &FakeStateStore{}
	state.Save(context.Background(), State{ResumeToken: saved})
	op := &fakeOpener{
		errs:    []error{mongo.CommandError{Code: 286, Message: "history lost"}},
		streams: []*fakeStream{nil, {start: before, err: errors.New("fin")}},
	}
	var resyncs int
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: state, Backoff: noWait,
		Resync: func(context.Context) error {
			resyncs++
			if len(op.openedWith()) != 2 {
				t.Errorf("convergence lancée avant d'avoir pris le jeton (%d ouvertures)", len(op.openedWith()))
			}
			return nil
		}}
	runUntil(t, r, func() bool { return len(op.openedWith()) >= 3 })
	opened := op.openedWith()
	if opened[1] != nil {
		t.Errorf("jeton pris en ouvrant avec %v, want sans jeton", opened[1])
	}
	if !bytes.Equal(opened[2], before) {
		t.Errorf("reprise avec %v, want le jeton d'avant la convergence", opened[2])
	}
	if resyncs != 1 || r.Status().Resyncs != 1 {
		t.Errorf("resyncs = %d / %d", resyncs, r.Status().Resyncs)
	}
}

// Même perte d'historique, signalée en cours de flux.
func TestReplicator_HistoryLostDuringIteration(t *testing.T) {
	op := &fakeOpener{streams: []*fakeStream{{err: mongo.CommandError{Code: 286}}}}
	var resyncs int
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: &FakeStateStore{}, Backoff: noWait,
		Resync: func(context.Context) error { resyncs++; return nil }}
	runUntil(t, r, func() bool { return r.Status().Resyncs == 1 })
	if resyncs != 1 {
		t.Errorf("resyncs = %d", resyncs)
	}
}

// Base initialisée mais sans point de reprise (flux indisponible au moment
// du seed : replica set pas encore configuré) : ce qui s'est écrit depuis
// n'est connu d'aucun flux — convergence complète d'abord.
func TestReplicator_StateWithoutTokenResyncsFirst(t *testing.T) {
	state := &FakeStateStore{}
	state.Save(context.Background(), State{SeededAt: time.Now()})
	before, _ := bson.Marshal(bson.D{{Key: "_data", Value: "now"}})
	op := &fakeOpener{streams: []*fakeStream{{start: before}}}
	var resyncs int
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: state, Backoff: noWait,
		Resync: func(context.Context) error { resyncs++; return nil }}
	runUntil(t, r, func() bool { return len(op.openedWith()) >= 2 })
	if resyncs != 1 {
		t.Errorf("resyncs = %d, want 1", resyncs)
	}
	if got := op.openedWith()[1]; !bytes.Equal(got, before) {
		t.Errorf("flux ouvert avec %v, want le jeton d'avant la convergence", got)
	}
}

func TestReplicator_InvalidateReopens(t *testing.T) {
	inv, _ := bson.Marshal(bson.D{{Key: "_id", Value: bson.D{{Key: "_data", Value: "inv"}}}, {Key: "operationType", Value: "invalidate"}})
	op := &fakeOpener{streams: []*fakeStream{{events: []bson.Raw{inv}}}}
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: &FakeStateStore{}, Backoff: noWait}
	runUntil(t, r, func() bool { return len(op.openedWith()) >= 2 })
	if got := op.openedWith()[1]; !bytes.Equal(got, tokenOf(inv)) {
		t.Errorf("rouvert avec %v, want le jeton de l'invalidate", got)
	}
}

// Une collection de contrôle n'atteint pas la cible, mais son jeton est
// enregistré : sinon il serait relu indéfiniment.
func TestReplicator_SkipsNonReplicatedCollections(t *testing.T) {
	ev := insertEvent(t, "jobs_deploycheck", "a", 1)
	target := NewFakeTarget()
	state := &FakeStateStore{}
	r := &Replicator{Opener: &fakeOpener{streams: []*fakeStream{{events: []bson.Raw{ev}}}}, Target: target, State: state, Backoff: noWait}
	runUntil(t, r, func() bool {
		st, _ := state.Load(context.Background())
		return st != nil && bytes.Equal(st.ResumeToken, tokenOf(ev))
	})
	if target.Len("jobs_deploycheck") != 0 {
		t.Error("collection de contrôle répliquée")
	}
}

// Une erreur à l'ouverture (replica set absent…) est dite telle quelle et
// retentée, sans arrêter l'application.
func TestReplicator_OpenErrorReportedAndRetried(t *testing.T) {
	op := &fakeOpener{errs: []error{errors.New("The $changeStream stage is only supported on replica sets"), errors.New("toujours pas")}}
	var mu sync.Mutex
	var seen []Status
	r := &Replicator{Opener: op, Target: NewFakeTarget(), State: &FakeStateStore{}}
	r.Backoff = func(int) time.Duration {
		mu.Lock()
		seen = append(seen, r.Status())
		mu.Unlock()
		return 0
	}
	runUntil(t, r, func() bool { return len(op.openedWith()) >= 3 })
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || !strings.Contains(seen[0].LastError, "replica sets") || seen[0].LastErrorSince.IsZero() {
		t.Errorf("statuts pendant les échecs = %+v", seen)
	}
	// La 3e ouverture réussit : l'erreur est effacée.
	if r.Status().LastError != "" {
		t.Errorf("LastError = %q après une ouverture réussie", r.Status().LastError)
	}
}

// Un conflit qui persiste (index unique heurté sur Atlas) ne bloque pas le
// flux indéfiniment : convergence complète.
func TestReplicator_PersistentConflictTriggersResync(t *testing.T) {
	ev := insertEvent(t, "jobs", "a", 1)
	target := &flakyTarget{FakeTarget: NewFakeTarget(), fails: 1000}
	var resyncs int
	r := &Replicator{Opener: &fakeOpener{streams: []*fakeStream{{events: []bson.Raw{ev}}}}, Target: target, State: &FakeStateStore{}, Backoff: noWait,
		Resync: func(context.Context) error { resyncs++; return nil }}
	runUntil(t, r, func() bool { return r.Status().Resyncs == 1 })
	if target.calls != MaxApplyAttempts {
		t.Errorf("essais = %d, want %d", target.calls, MaxApplyAttempts)
	}
}

func TestReplicator_StopsOnContextCancel(t *testing.T) {
	r := &Replicator{Opener: &fakeOpener{}, Target: NewFakeTarget(), State: &FakeStateStore{}, Backoff: noWait}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	if !r.Status().Running {
		t.Error("Running = false pendant Run")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run ne s'arrête pas")
	}
	if r.Status().Running {
		t.Error("Running = true après l'arrêt")
	}
}
