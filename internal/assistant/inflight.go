package assistant

import "sync"

// inflight : les réponses en préparation. Comme sync.WaitGroup, mais Add est
// permis pendant un Wait — une relance part de la goroutine d'un
// traitement de document, à n'importe quel moment.
type inflight struct {
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

func (f *inflight) init() {
	if f.cond == nil {
		f.cond = sync.NewCond(&f.mu)
	}
}

func (f *inflight) Add() {
	f.mu.Lock()
	f.init()
	f.n++
	f.mu.Unlock()
}

func (f *inflight) Done() {
	f.mu.Lock()
	f.init()
	f.n--
	if f.n <= 0 {
		f.n = 0
		f.cond.Broadcast()
	}
	f.mu.Unlock()
}

// Wait attend qu'aucune réponse ne soit plus en préparation.
func (f *inflight) Wait() {
	f.mu.Lock()
	f.init()
	for f.n > 0 {
		f.cond.Wait()
	}
	f.mu.Unlock()
}
