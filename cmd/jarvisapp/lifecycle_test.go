package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// logBuf : un journal capturé, sûr en concurrence.
type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (b *logBuf) logf(format string, args ...any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, fmt.Sprintf(format, args...))
}

func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

// exitRecorder : un faux os.Exit.
type exitRecorder struct {
	mu    sync.Mutex
	codes []int
}

func (e *exitRecorder) exit(code int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.codes = append(e.codes, code)
}

func (e *exitRecorder) get() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int(nil), e.codes...)
}

func listenLocal(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

// serveAsync lance Serve et rend un canal qui reçoit son résultat.
func serveAsync(lc *lifecycle, ln net.Listener, h http.Handler) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- lc.Serve(ln, h) }()
	return ch
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
}

// waitServing attend que le serveur réponde.
func waitServing(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.Dial("tcp", addr)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("serveur jamais à l'écoute")
}

// waitClosed : la connexion doit être fermée par le serveur avant within.
func waitClosed(t *testing.T, conn net.Conn, within time.Duration) {
	t.Helper()
	start := time.Now()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 4096)
	for {
		_, err := conn.Read(buf)
		if err == nil {
			continue
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatalf("connexion jamais fermée par le serveur (%v)", time.Since(start))
		}
		break
	}
	if d := time.Since(start); d > within {
		t.Fatalf("connexion fermée après %v, voulu moins de %v", d, within)
	}
}

func TestNewHTTPServer_Timeouts(t *testing.T) {
	srv := newHTTPServer(okHandler(), defaultHTTPTimeouts)
	if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 2*time.Minute {
		t.Errorf("délais = en-tête %v, inactivité %v ; voulu 10s et 2m", srv.ReadHeaderTimeout, srv.IdleTimeout)
	}
	// Téléchargements et import en masse sont longs : aucun délai global.
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Errorf("ReadTimeout %v, WriteTimeout %v : voulu aucun délai global", srv.ReadTimeout, srv.WriteTimeout)
	}
	if srv.Handler == nil {
		t.Error("handler absent")
	}
}

func TestLifecycle_SlowClientHeaderIsCut(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Timeouts: httpTimeouts{ReadHeader: 100 * time.Millisecond, Idle: time.Second}})
	defer lc.Stop("fin du test")
	ln := listenLocal(t)
	serveAsync(lc, ln, okHandler())
	waitServing(t, ln.Addr().String())
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\n")
	waitClosed(t, conn, 2*time.Second)
}

func TestLifecycle_IdleKeepAliveIsClosed(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Timeouts: httpTimeouts{ReadHeader: time.Second, Idle: 100 * time.Millisecond}})
	defer lc.Stop("fin du test")
	ln := listenLocal(t)
	serveAsync(lc, ln, okHandler())
	waitServing(t, ln.Addr().String())
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	waitClosed(t, conn, 2*time.Second)
}

func TestLifecycle_LongResponseNotCut(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Timeouts: httpTimeouts{ReadHeader: 100 * time.Millisecond, Idle: 100 * time.Millisecond}})
	defer lc.Stop("fin du test")
	ln := listenLocal(t)
	serveAsync(lc, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 5; i++ {
			fmt.Fprintf(w, "morceau %d\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	resp, err := http.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || !strings.Contains(string(body), "morceau 4") {
		t.Errorf("réponse longue coupée : %q, %v", body, err)
	}
}

func TestLifecycle_StopCancelsContextAndWaitsLoops(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 2 * time.Second})
	var finished atomic.Bool
	lc.Go("boucle", func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		finished.Store(true)
	})
	lc.Stop("test")
	if lc.Context().Err() == nil {
		t.Error("contexte racine non annulé")
	}
	if !finished.Load() {
		t.Error("Stop a rendu avant la fin de la boucle")
	}
	select {
	case <-lc.Done():
	default:
		t.Error("Done non fermé après Stop")
	}
}

func TestLifecycle_StopIsBounded(t *testing.T) {
	var log logBuf
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 100 * time.Millisecond, Logf: log.logf})
	release := make(chan struct{})
	defer close(release)
	lc.Go("têtue", func(ctx context.Context) {
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
	})
	start := time.Now()
	lc.Stop("test")
	if d := time.Since(start); d > time.Second {
		t.Errorf("Stop a pris %v, voulu borné", d)
	}
	if !strings.Contains(log.String(), "têtue") {
		t.Errorf("journal sans la boucle encore en cours : %q", log.String())
	}
}

func TestLifecycle_StopDrainsInFlightRequest(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 2 * time.Second})
	ln := listenLocal(t)
	entered := make(chan struct{})
	served := serveAsync(lc, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		time.Sleep(100 * time.Millisecond)
		io.WriteString(w, "fini")
	}))
	addr := ln.Addr().String()
	type result struct {
		code int
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/")
		if err != nil {
			got <- result{err: err}
			return
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		got <- result{code: resp.StatusCode}
	}()
	<-entered
	lc.Stop("test")
	r := <-got
	if r.err != nil || r.code != http.StatusOK {
		t.Errorf("requête en cours : %d, %v ; voulu 200", r.code, r.err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve = %v, voulu nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Serve n'a pas rendu")
	}
	if c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
		c.Close()
		t.Error("nouvelle connexion acceptée après l'arrêt")
	}
}

func TestLifecycle_StopForcesCloseAfterGrace(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 100 * time.Millisecond})
	ln := listenLocal(t)
	entered := make(chan struct{})
	served := serveAsync(lc, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}))
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err == nil {
			resp.Body.Close()
		}
	}()
	<-entered
	start := time.Now()
	lc.Stop("test")
	if d := time.Since(start); d > time.Second {
		t.Errorf("Stop a pris %v", d)
	}
	select {
	case <-served:
	case <-time.After(time.Second):
		t.Fatal("Serve n'a pas rendu")
	}
}

func TestLifecycle_StopOnceConcurrent(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: time.Second})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); lc.Stop("test") }()
	}
	wg.Wait()
	<-lc.Done()
}

func TestLifecycle_StopBeforeServe(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{})
	lc.Stop("signal pendant l'initialisation")
	ln := listenLocal(t)
	addr := ln.Addr().String()
	done := serveAsync(lc, ln, okHandler())
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Serve ne rend pas après un arrêt")
	}
	if c, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
		c.Close()
		t.Error("écoute restée ouverte")
	}
}

func TestLifecycle_GoAfterStopDoesNotRun(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 50 * time.Millisecond})
	lc.Stop("test")
	ran := make(chan struct{}, 1)
	lc.Go("tardive", func(ctx context.Context) { ran <- struct{}{} })
	select {
	case <-ran:
		t.Error("boucle lancée après l'arrêt")
	case <-time.After(50 * time.Millisecond):
	}
	// Le compteur n'a pas bougé : attendre rend tout de suite.
	waited := make(chan struct{})
	go func() { lc.wg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Error("WaitGroup incrémenté pour une boucle jamais lancée")
	}
}

func TestLifecycle_SignalStopsThenSecondSignalExits(t *testing.T) {
	var ex exitRecorder
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: time.Second, Exit: ex.exit})
	ch := make(chan os.Signal, 2)
	lc.HandleSignals(ch)
	ch <- syscall.SIGTERM
	select {
	case <-lc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("arrêt non déclenché par SIGTERM")
	}
	if c := ex.get(); len(c) != 0 {
		t.Errorf("Exit appelé sur un seul signal : %v", c)
	}

	// Pendant un arrêt qui traîne, un second signal force la sortie.
	var ex2 exitRecorder
	lc2 := newLifecycle(context.Background(), lifecycleConfig{Grace: 2 * time.Second, Exit: ex2.exit})
	release := make(chan struct{})
	defer close(release)
	lc2.Go("têtue", func(ctx context.Context) { <-release })
	ch2 := make(chan os.Signal, 2)
	lc2.HandleSignals(ch2)
	ch2 <- syscall.SIGTERM
	time.Sleep(100 * time.Millisecond)
	ch2 <- syscall.SIGINT
	deadline := time.Now().Add(time.Second)
	for len(ex2.get()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c := ex2.get(); len(c) != 1 || c[0] != 1 {
		t.Errorf("second signal : Exit = %v, voulu [1]", c)
	}
}

func TestLifecycle_RestarterStopsBeforeExec(t *testing.T) {
	var ex exitRecorder
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 2 * time.Second, Exit: ex.exit})
	ln := listenLocal(t)
	served := serveAsync(lc, ln, okHandler())
	waitServing(t, ln.Addr().String())
	var loopDone atomic.Bool
	lc.Go("boucle", func(ctx context.Context) {
		<-ctx.Done()
		time.Sleep(30 * time.Millisecond)
		loopDone.Store(true)
	})
	restart := lc.Restarter(func(bin string) error {
		if bin != "/bin/jarvisapp" {
			t.Errorf("binaire = %q", bin)
		}
		if lc.Context().Err() == nil {
			t.Error("Exec avant l'annulation du contexte racine")
		}
		if !loopDone.Load() {
			t.Error("Exec avant la fin des boucles")
		}
		select {
		case <-lc.Done():
		default:
			t.Error("Exec avant la fin de l'arrêt")
		}
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("Serve = %v", err)
			}
		default:
			t.Error("Exec alors que le serveur HTTP tourne encore")
		}
		return nil
	})
	if err := restart("/bin/jarvisapp"); err != nil {
		t.Errorf("restart = %v", err)
	}
	if c := ex.get(); len(c) != 0 {
		t.Errorf("Exit appelé sur un redémarrage réussi : %v", c)
	}
}

func TestLifecycle_RestarterExecFailureExits(t *testing.T) {
	var ex exitRecorder
	var log logBuf
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 100 * time.Millisecond, Exit: ex.exit, Logf: log.logf})
	boom := errors.New("exec impossible")
	err := lc.Restarter(func(string) error { return boom })("/bin/x")
	if !errors.Is(err, boom) {
		t.Errorf("restart = %v, voulu l'erreur d'Exec", err)
	}
	if c := ex.get(); len(c) != 1 || c[0] != 1 {
		t.Errorf("Exit = %v, voulu [1]", c)
	}
	if !strings.Contains(log.String(), "lanceur") {
		t.Errorf("journal = %q, voulu l'explication du retour arrière", log.String())
	}
}

func TestLifecycle_WaitReturnsAfterSignalStop(t *testing.T) {
	lc := newLifecycle(context.Background(), lifecycleConfig{Grace: 100 * time.Millisecond})
	lc.Stop("test")
	done := make(chan struct{})
	go func() { lc.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Wait bloque après un arrêt par signal")
	}
}
