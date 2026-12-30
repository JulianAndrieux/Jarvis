package assistant

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type replyCall struct {
	scope  tenancy.Scope
	convID string
	msg    Message
}

type replyRecorder struct {
	mu    sync.Mutex
	calls []replyCall
}

func (r *replyRecorder) hook(sc tenancy.Scope, id string, m Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, replyCall{sc, id, m})
}

func (r *replyRecorder) get() []replyCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]replyCall(nil), r.calls...)
}

func TestService_OnReply_AfterAsk(t *testing.T) {
	runner := &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "ok"}, nil }}
	svc, _ := newService(runner)
	rec := &replyRecorder{}
	svc.OnReply = rec.hook
	alice := userScope("envA", "alice")
	conv, err := svc.Start(tenancy.WithScope(context.Background(), alice), "bonjour")
	if err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	c := rec.get()
	if len(c) != 1 || c[0].scope != alice || c[0].convID != conv.ID || c[0].msg.Text != "ok" || c[0].msg.Error != "" {
		t.Fatalf("OnReply = %+v", c)
	}

	// Une erreur du modèle est annoncée aussi.
	runner.script = func(context.Context, Request) (Reply, error) { return Reply{}, errors.New("panne") }
	if err := svc.Ask(tenancy.WithScope(context.Background(), alice), conv.ID, "encore"); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if c := rec.get(); len(c) != 2 || c[1].msg.Error == "" {
		t.Fatalf("OnReply après erreur = %+v", c)
	}
}

// AskAndWait (consignes planifiées) a son propre crochet : pas OnReply.
func TestService_OnReply_NotForAskAndWait(t *testing.T) {
	runner := &fakeRunner{script: func(context.Context, Request) (Reply, error) { return Reply{Text: "résumé"}, nil }}
	svc, _ := newService(runner)
	rec := &replyRecorder{}
	svc.OnReply = rec.hook
	scope := tenancy.LocalScope()
	conv, _ := svc.StartFor(context.Background(), scope, "t", "s")
	if _, err := svc.AskAndWait(context.Background(), scope, conv.ID, "Résume"); err != nil {
		t.Fatal(err)
	}
	if c := rec.get(); len(c) != 0 {
		t.Fatalf("OnReply appelé : %+v", c)
	}
}

type runCall struct {
	scope  tenancy.Scope
	sc     Schedule
	convID string
	run    ScheduleRun
}

func TestScheduler_OnRun_OKAndError(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 24, 6, 0))
	var calls []runCall
	f.sch.OnRun = func(scope tenancy.Scope, sc Schedule, convID string, run ScheduleRun) {
		calls = append(calls, runCall{scope, sc, convID, run})
	}
	s := f.create(t, "Résume", morning)
	f.clock.set(at(loc, 2026, 12, 24, 7, 30))
	f.sch.Tick(context.Background())
	got := f.get(t, s.ID)
	if len(calls) != 1 || calls[0].run.Status != RunOK || calls[0].convID != got.ConversationID ||
		calls[0].scope.Env != "envA" || calls[0].scope.User != "alice" || calls[0].sc.ID != s.ID {
		t.Fatalf("OnRun = %+v", calls)
	}

	f.runner.script = func(context.Context, Request) (Reply, error) { return Reply{}, errors.New("panne") }
	f.clock.set(at(loc, 2026, 12, 25, 7, 30))
	f.sch.Tick(context.Background())
	if len(calls) != 2 || calls[1].run.Status != RunError || calls[1].run.Error == "" {
		t.Fatalf("OnRun après erreur = %+v", calls)
	}
}

func TestScheduler_OnRun_NotForDeferredOrSkipped(t *testing.T) {
	loc := lux(t)
	f := newSchedFixture(t, at(loc, 2026, 12, 23, 22, 0))
	n := 0
	f.sch.OnRun = func(tenancy.Scope, Schedule, string, ScheduleRun) { n++ }
	f.runner.script = func(context.Context, Request) (Reply, error) {
		return Reply{}, &DeferredError{Until: at(loc, 2026, 12, 23, 23, 30), Reason: "limite"}
	}
	f.create(t, "Bilan", Frequency{Kind: FreqDaily, Hour: 23})
	f.clock.set(at(loc, 2026, 12, 23, 23, 0))
	f.sch.Tick(context.Background()) // reportée
	f.clock.set(at(loc, 2026, 12, 25, 12, 0))
	f.sch.Tick(context.Background()) // sautée (plus de 12 h)
	if n != 0 {
		t.Fatalf("OnRun appelé %d fois", n)
	}
}
