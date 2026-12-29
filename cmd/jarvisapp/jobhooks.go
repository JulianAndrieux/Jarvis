package main

import (
	"sync"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

// jobFinishHooks : plusieurs abonnés à JobManager.OnFinish (copie locale
// des résultats, relance de l'assistant quand un document joint est prêt).
// OnFinish est posé une fois, avant que des traitements tournent ; les
// abonnés s'ajoutent ensuite, sous verrou — réaffecter OnFinish plus tard
// serait une data race avec les traitements déjà lancés.
type jobFinishHooks struct {
	mu  sync.RWMutex
	fns []func(webapp.Job)
}

func (h *jobFinishHooks) Add(fn func(webapp.Job)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fns = append(h.fns, fn)
}

// Call appelle les abonnés dans l'ordre d'inscription.
func (h *jobFinishHooks) Call(job webapp.Job) {
	h.mu.RLock()
	fns := append([](func(webapp.Job)){}, h.fns...)
	h.mu.RUnlock()
	for _, fn := range fns {
		fn(job)
	}
}
