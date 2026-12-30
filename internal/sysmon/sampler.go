package sysmon

import (
	"context"
	"sync"
	"time"
)

// Sampler lit la Source à intervalle régulier et garde en mémoire les
// derniers échantillons (Keep, 240 par défaut : une heure à 15 s).
type Sampler struct {
	Source   Source
	Interval time.Duration
	Keep     int
	// Logf : une erreur de lecture n'est journalisée qu'à son changement.
	Logf func(format string, args ...any)

	mu      sync.Mutex
	prev    Raw
	hasPrev bool
	ring    []Sample
	lastErr string
}

// Tick fait une lecture ; la première ne produit pas d'échantillon (un
// débit demande deux points).
func (s *Sampler) Tick(ctx context.Context) {
	raw, err := s.Source.Read(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if len(raw.Errors) > 0 {
		msg = raw.Errors[0]
	}
	if msg != s.lastErr && msg != "" && s.Logf != nil {
		s.Logf("supervision : %s", msg)
	}
	s.lastErr = msg
	if err != nil {
		return
	}
	if s.hasPrev {
		keep := s.Keep
		if keep <= 0 {
			keep = 240
		}
		s.ring = append(s.ring, Compute(s.prev, raw))
		if len(s.ring) > keep {
			s.ring = append([]Sample(nil), s.ring[len(s.ring)-keep:]...)
		}
	}
	s.prev, s.hasPrev = raw, true
}

// Run échantillonne jusqu'à l'annulation du contexte.
func (s *Sampler) Run(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	s.Tick(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Tick(ctx)
		}
	}
}

// Latest : le dernier échantillon, s'il y en a un.
func (s *Sampler) Latest() (Sample, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ring) == 0 {
		return Sample{}, false
	}
	return s.ring[len(s.ring)-1], true
}

// History : une copie des échantillons gardés, du plus ancien au plus
// récent.
func (s *Sampler) History() []Sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sample(nil), s.ring...)
}
