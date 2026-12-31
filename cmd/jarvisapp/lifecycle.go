package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Arrêt propre de l'application (audit SEC-07, QUA-03) : un serveur HTTP à
// délais, un contexte racine annulé sur signal ou avant un redémarrage de
// déploiement, et une attente bornée des boucles de fond.

const (
	httpReadHeaderTimeout = 10 * time.Second
	httpIdleTimeout       = 2 * time.Minute
	shutdownGrace         = 10 * time.Second
)

// httpTimeouts : les délais du serveur HTTP. Ni ReadTimeout ni WriteTimeout
// globaux : les téléchargements et l'import en masse sont longs.
type httpTimeouts struct{ ReadHeader, Idle time.Duration }

var defaultHTTPTimeouts = httpTimeouts{ReadHeader: httpReadHeaderTimeout, Idle: httpIdleTimeout}

// newHTTPServer : le serveur de l'application, avec ses délais.
func newHTTPServer(h http.Handler, t httpTimeouts) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: t.ReadHeader, IdleTimeout: t.Idle}
}

type lifecycleConfig struct {
	Grace    time.Duration        // attente maximale à l'arrêt (défaut shutdownGrace)
	Timeouts httpTimeouts         // défaut defaultHTTPTimeouts
	Logf     func(string, ...any) // journal (défaut : rien)
	Exit     func(int)            // défaut os.Exit
}

// lifecycle : contexte racine, boucles suivies et serveur HTTP.
type lifecycle struct {
	cfg    lifecycleConfig
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	wg      sync.WaitGroup
	srv     *http.Server
	running map[string]int

	stopOnce   sync.Once
	done       chan struct{}
	restarting atomic.Bool
}

func newLifecycle(parent context.Context, cfg lifecycleConfig) *lifecycle {
	if cfg.Grace <= 0 {
		cfg.Grace = shutdownGrace
	}
	if cfg.Timeouts == (httpTimeouts{}) {
		cfg.Timeouts = defaultHTTPTimeouts
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Exit == nil {
		cfg.Exit = os.Exit
	}
	ctx, cancel := context.WithCancel(parent)
	return &lifecycle{cfg: cfg, ctx: ctx, cancel: cancel, running: map[string]int{}, done: make(chan struct{})}
}

// Context : le contexte racine, annulé à l'arrêt.
func (l *lifecycle) Context() context.Context { return l.ctx }

// Done : fermé une fois l'arrêt terminé (ou son délai écoulé).
func (l *lifecycle) Done() <-chan struct{} { return l.done }

// Go lance une boucle de fond sur le contexte racine ; l'arrêt l'attend.
// Après l'arrêt, rien n'est lancé.
func (l *lifecycle) Go(name string, fn func(ctx context.Context)) {
	l.mu.Lock()
	if l.ctx.Err() != nil {
		l.mu.Unlock()
		return
	}
	l.wg.Add(1)
	l.running[name]++
	l.mu.Unlock()
	go func() {
		defer func() {
			l.mu.Lock()
			if l.running[name]--; l.running[name] <= 0 {
				delete(l.running, name)
			}
			l.mu.Unlock()
			l.wg.Done()
		}()
		fn(l.ctx)
	}()
}

// Serve sert h sur ln jusqu'à l'arrêt ; nil après un arrêt (y compris
// demandé avant l'appel : ln est alors fermé aussitôt).
func (l *lifecycle) Serve(ln net.Listener, h http.Handler) error {
	srv := newHTTPServer(h, l.cfg.Timeouts)
	l.mu.Lock()
	if l.ctx.Err() != nil {
		l.mu.Unlock()
		ln.Close()
		return nil
	}
	l.srv = srv
	l.mu.Unlock()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Stop arrête l'application une seule fois : annule le contexte racine,
// ferme le serveur HTTP en laissant finir les requêtes en cours, attend les
// boucles — le tout borné par Grace. Bloque jusqu'à la fin de l'arrêt.
func (l *lifecycle) Stop(reason string) {
	l.stopOnce.Do(func() {
		l.cfg.Logf("jarvisapp: arrêt : %s", reason)
		l.mu.Lock()
		l.cancel()
		srv := l.srv
		l.mu.Unlock()

		grace, cancel := context.WithTimeout(context.Background(), l.cfg.Grace)
		defer cancel()
		var parts sync.WaitGroup
		if srv != nil {
			parts.Add(1)
			go func() {
				defer parts.Done()
				if err := srv.Shutdown(grace); err != nil {
					l.cfg.Logf("jarvisapp: arrêt : requêtes encore en cours après %s, connexions fermées", l.cfg.Grace)
					srv.Close()
				}
			}()
		}
		loops := make(chan struct{})
		go func() { l.wg.Wait(); close(loops) }()
		select {
		case <-loops:
		case <-grace.Done():
			l.mu.Lock()
			names := make([]string, 0, len(l.running))
			for n := range l.running {
				names = append(names, n)
			}
			l.mu.Unlock()
			sort.Strings(names)
			l.cfg.Logf("jarvisapp: arrêt : boucles encore en cours après %s : %s", l.cfg.Grace, strings.Join(names, ", "))
		}
		parts.Wait()
		close(l.done)
	})
	<-l.done
}

// HandleSignals : le premier signal arrête l'application, un second pendant
// l'arrêt force la sortie.
func (l *lifecycle) HandleSignals(ch <-chan os.Signal) {
	go func() {
		sig, ok := <-ch
		if !ok {
			return
		}
		go l.Stop("signal " + sig.String())
		select {
		case <-l.done:
		case sig2, ok := <-ch:
			if ok {
				l.cfg.Logf("jarvisapp: second signal (%s) : sortie immédiate", sig2)
				l.cfg.Exit(1)
			}
		}
	}()
}

// Restarter enveloppe le redémarrage d'un déploiement (syscall.Exec) :
// l'application s'arrête proprement d'abord. Un Exec en échec fait sortir
// le processus — le marqueur de déploiement est encore là, le lanceur
// rétablit l'ancienne version (retour arrière du jalon 30).
func (l *lifecycle) Restarter(exec func(string) error) func(string) error {
	return func(bin string) error {
		l.restarting.Store(true)
		l.Stop("redémarrage sur la nouvelle version")
		err := exec(bin)
		if err != nil {
			l.cfg.Logf("jarvisapp: redémarrage impossible (%v) : sortie, le lanceur rétablira l'ancienne version", err)
			l.cfg.Exit(1)
		}
		return err
	}
}

// Wait attend la fin de l'arrêt. Pendant un redémarrage, le processus va
// être remplacé (ou sortir) : Wait ne rend pas, main ne doit pas finir.
func (l *lifecycle) Wait() {
	<-l.done
	if l.restarting.Load() {
		select {}
	}
}
