package assistant

import (
	"testing"
	"time"
)

// Une relance (DocumentFinished, depuis la goroutine d'un traitement) peut
// démarrer pendant qu'un Wait est en cours : sync.WaitGroup l'interdit
// (« WaitGroup is reused before previous Wait has returned »).
func TestInflight_AddDuringWait(t *testing.T) {
	var f inflight
	for i := 0; i < 200; i++ {
		f.Add()
		done := make(chan struct{})
		go func() {
			f.Wait()
			close(done)
		}()
		go func() {
			f.Add()
			f.Done()
			f.Done()
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Wait ne rend pas la main")
		}
	}
	f.Wait() // à zéro : rend la main tout de suite
}
