package main

import (
	"sync"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

func TestJobFinishHooks_CallsAllInOrder(t *testing.T) {
	var h jobFinishHooks
	var got []string
	h.Add(func(j webapp.Job) { got = append(got, "a:"+j.ID) })
	h.Add(func(j webapp.Job) { got = append(got, "b:"+j.ID) })
	h.Call(webapp.Job{ID: "x"})
	if len(got) != 2 || got[0] != "a:x" || got[1] != "b:x" {
		t.Errorf("appels = %v", got)
	}
	// Sans abonné : rien, sans panique.
	var empty jobFinishHooks
	empty.Call(webapp.Job{ID: "y"})
}

func TestJobFinishHooks_ConcurrentAddAndCall(t *testing.T) {
	var h jobFinishHooks
	var mu sync.Mutex
	n := 0
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.Add(func(webapp.Job) {
				mu.Lock()
				n++
				mu.Unlock()
			})
		}()
		go func() {
			defer wg.Done()
			h.Call(webapp.Job{})
		}()
	}
	wg.Wait()
	mu.Lock()
	before := n
	mu.Unlock()
	h.Call(webapp.Job{})
	mu.Lock()
	defer mu.Unlock()
	if n-before != 20 {
		t.Errorf("dernier appel : %d abonnés appelés, veut 20", n-before)
	}
}
