package gate

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Un traitement IA demandé sur des documents indexés (import en masse)
// passe après un import normal, même arrivé plus tard.
func TestAcquireFairPriority_NormalWaiterServedBeforeEarlierLowWaiter(t *testing.T) {
	g := New(1)
	ctx := context.Background()
	release := g.Acquire()

	var mu sync.Mutex
	var served []string
	var wg sync.WaitGroup
	enqueue := func(label string, prio Priority, want int) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := g.AcquireFairPriority(ctx, Documents, "A", prio)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			served = append(served, label)
			mu.Unlock()
			rel()
		}()
		waitPending(t, g, want)
	}
	enqueue("low", PriorityLow, 1)
	enqueue("normal", PriorityNormal, 2)
	release()
	wg.Wait()

	if len(served) != 2 || served[0] != "normal" || served[1] != "low" {
		t.Fatalf("ordre = %v, veut [normal low]", served)
	}
}

func TestAcquireFairPriority_LowServedWhenNoNormalWaiting(t *testing.T) {
	g := New(1)
	ctx := context.Background()
	// Porte libre : passe tout de suite.
	rel, err := g.AcquireFairPriority(ctx, Documents, "A", PriorityLow)
	if err != nil {
		t.Fatal(err)
	}
	// Porte tenue : passe à la libération.
	done := make(chan struct{})
	go func() {
		r, err := g.AcquireFairPriority(ctx, Documents, "A", PriorityLow)
		if err != nil {
			t.Error(err)
		} else {
			r()
		}
		close(done)
	}()
	waitPending(t, g, 1)
	rel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("le travail de priorité basse n'a jamais été servi")
	}
}

func TestAcquireFairPriority_LowIsFairBetweenEnvironments(t *testing.T) {
	g := New(1)
	ctx := context.Background()
	release := g.Acquire()

	var mu sync.Mutex
	var served []string
	var wg sync.WaitGroup
	n := 0
	enqueue := func(env tenancy.EnvID, label string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := g.AcquireFairPriority(ctx, Documents, env, PriorityLow)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			served = append(served, label)
			mu.Unlock()
			rel()
		}()
		n++
		waitPending(t, g, n)
	}
	enqueue("A", "A1")
	enqueue("A", "A2")
	enqueue("A", "A3")
	enqueue("B", "B1")
	release()
	wg.Wait()
	if len(served) != 4 || served[3] == "B1" {
		t.Fatalf("ordre = %v : B a attendu derrière tous les travaux de A", served)
	}
}

func TestAcquireFairPriority_LowCancelledWithdraws(t *testing.T) {
	g := New(1)
	release := g.Acquire()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := g.AcquireFairPriority(ctx, Documents, "A", PriorityLow)
		errc <- err
	}()
	waitPending(t, g, 1)
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("une attente annulée doit échouer")
	}
	release()
	rel, err := g.AcquireFairPriority(context.Background(), Documents, "B", PriorityNormal)
	if err != nil {
		t.Fatalf("la porte est restée occupée : %v", err)
	}
	rel()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pending != 0 || g.held != 0 {
		t.Fatalf("pending=%d held=%d, veut 0/0", g.pending, g.held)
	}
}

// Pas de préemption : un travail de priorité basse commencé garde la porte.
func TestAcquireFairPriority_NoPreemption(t *testing.T) {
	g := New(1)
	ctx := context.Background()
	rel, err := g.AcquireFairPriority(ctx, Documents, "A", PriorityLow)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		r, err := g.AcquireFairPriority(ctx, Documents, "A", PriorityNormal)
		if err == nil {
			r()
		}
		close(got)
	}()
	waitPending(t, g, 1)
	select {
	case <-got:
		t.Fatal("le travail normal a préempté le travail de priorité basse")
	case <-time.After(50 * time.Millisecond):
	}
	rel()
	<-got
}

// Waiting compte les travaux en file, toutes priorités confondues.
func TestGate_Waiting(t *testing.T) {
	g := New(1)
	if g.Waiting() != 0 {
		t.Fatal("porte neuve : personne n'attend")
	}
	release := g.Acquire()
	done := make(chan struct{})
	go func() {
		r, err := g.AcquireFairPriority(context.Background(), Documents, "A", PriorityLow)
		if err == nil {
			r()
		}
		close(done)
	}()
	waitPending(t, g, 1)
	if g.Waiting() != 1 {
		t.Fatalf("Waiting = %d, veut 1", g.Waiting())
	}
	release()
	<-done
	if g.Waiting() != 0 {
		t.Fatalf("Waiting = %d, veut 0", g.Waiting())
	}
}
