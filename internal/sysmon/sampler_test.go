package sysmon

import (
	"context"
	"sync"
	"testing"
	"time"
)

// countingSource : chaque lecture avance l'horloge de 10 s et le CPU de
// 100 jiffies dont 50 d'inactivité.
type countingSource struct {
	mu sync.Mutex
	n  uint64
	t0 time.Time
}

func (c *countingSource) Read(context.Context) (Raw, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return Raw{
		At:     c.t0.Add(time.Duration(c.n) * 10 * time.Second),
		HasCPU: true,
		CPU:    CPUTimes{User: 50 * c.n, Idle: 50 * c.n},
	}, nil
}

func TestSampler_NeedsTwoReadsAndBoundsHistory(t *testing.T) {
	s := &Sampler{Source: &countingSource{t0: time.Now()}, Keep: 3}
	ctx := context.Background()
	s.Tick(ctx)
	if _, ok := s.Latest(); ok {
		t.Fatal("un échantillon après une seule lecture")
	}
	if len(s.History()) != 0 {
		t.Fatal("historique non vide après une lecture")
	}
	for i := 0; i < 5; i++ {
		s.Tick(ctx)
	}
	h := s.History()
	if len(h) != 3 {
		t.Fatalf("historique = %d, veut 3", len(h))
	}
	if !h[0].At.Before(h[2].At) {
		t.Error("historique pas du plus ancien au plus récent")
	}
	latest, ok := s.Latest()
	if !ok || latest.CPUPercent != 50 || !latest.At.Equal(h[2].At) {
		t.Errorf("dernier = %+v", latest)
	}
	// Une copie : la modifier ne change rien.
	h[0].CPUPercent = 999
	if s.History()[0].CPUPercent == 999 {
		t.Error("History rend la tranche interne")
	}
}

func TestSampler_RunStopsOnCancel(t *testing.T) {
	s := &Sampler{Source: &countingSource{t0: time.Now()}, Interval: time.Millisecond, Keep: 10}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for len(s.History()) < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run ne s'arrête pas")
	}
	if len(s.History()) < 2 {
		t.Error("Run n'a pas échantillonné")
	}
}
