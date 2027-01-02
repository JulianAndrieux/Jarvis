package netwatch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeTailscale : obeys=false, le blocage est accepté mais sans effet.
func fakeTailscale(t *testing.T, scope string, obeys bool) (*Blocker, *[]string) {
	t.Helper()
	var calls []string
	authorized := "true"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/api/v2/oauth/token" {
			io.WriteString(w, `{"access_token":"jeton","expires_in":3600,"scope":"`+scope+`"}`)
			return
		}
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(body))
		if r.Method == http.MethodPost {
			if obeys {
				authorized = "false"
			}
			return // corps vide
		}
		io.WriteString(w, `{"nodeId":"tel","authorized":`+authorized+`}`)
	}))
	t.Cleanup(srv.Close)
	p := filepath.Join(t.TempDir(), "b.json")
	os.WriteFile(p, []byte(`{"client_id":"a","client_secret":"`+secretForTest+`"}`), 0o600)
	return &Blocker{Path: p, Base: srv.URL}, &calls
}

// Norme : le blocage ne sait que fermer un appareil, puis vérifier.
func TestBlocker_OnlyCloses(t *testing.T) {
	b, calls := fakeTailscale(t, "devices:core", true)
	if err := b.Block(context.Background(), "tel"); err != nil {
		t.Fatal(err)
	}
	want := []string{`POST /api/v2/device/tel/authorized {"authorized":false}`, "GET /api/v2/device/tel "}
	if !slices.Equal(*calls, want) {
		t.Errorf("requêtes %q", *calls)
	}
}

func TestBlocker_Refuses(t *testing.T) {
	for _, scope := range []string{"all", "devices:core policy_file", "devices:core:read", ""} {
		b, calls := fakeTailscale(t, scope, true)
		if err := b.Block(context.Background(), "tel"); !errors.Is(err, ErrBlockScope) || len(*calls) != 0 {
			t.Errorf("droits %q : %v, %q", scope, err, *calls)
		}
	}
	b, _ := fakeTailscale(t, "devices:core", false)
	if err := b.Block(context.Background(), "tel"); !errors.Is(err, ErrNotBlocked) {
		t.Errorf("sans effet : %v", err)
	}
	b.Path += "absent"
	if err := b.Block(context.Background(), "tel"); !errors.Is(err, ErrNoBlockKey) || b.Ready() {
		t.Errorf("sans clé : %v", err)
	}
}

type stubBlocker struct {
	ids []string
	err error
}

func (s *stubBlocker) Block(_ context.Context, id string) error {
	s.ids = append(s.ids, id)
	return s.err
}

func TestWatcher_Block(t *testing.T) {
	now, ctx := t0, context.Background()
	path := filepath.Join(t.TempDir(), "n.json")
	p := &fakeProber{snap: healthy()}
	p.snap.Console = &Console{Approval: true, At: t0}
	b := &stubBlocker{}
	w, got := newWatcher(t, p, path)
	w.Blocker, w.Now = b, func() time.Time { return now }
	w.Check(ctx)
	if _, err := w.Block(ctx, "pc"); !errors.Is(err, ErrBlockSelf) {
		t.Errorf("ce PC : %v", err)
	}
	if _, err := w.Block(ctx, "inconnu"); !errors.Is(err, ErrBlockAbsent) {
		t.Errorf("inconnu : %v", err)
	}
	b.err = errors.New("panne")
	if _, err := w.Block(ctx, "tel"); err == nil || len(w.Status().Blocked) != 0 {
		t.Error("échec annoncé comme un blocage")
	}
	b.err, now = nil, now.Add(time.Minute)
	if _, err := w.Block(ctx, "tel"); err != nil || len(w.Status().Blocked) != 1 {
		t.Fatalf("%v %+v", err, w.Status().Blocked)
	}
	if !slices.Equal(b.ids, []string{"tel", "tel"}) {
		t.Errorf("appels %q", b.ids)
	}

	// Redémarrage, console lue avant le blocage, puis après.
	w, got = newWatcher(t, p, path)
	w.Check(ctx)
	if len(w.Status().Blocked) != 1 {
		t.Error("blocage oublié par une lecture plus ancienne ou un redémarrage")
	}
	p.snap.Console = &Console{Approval: true, At: now.Add(time.Minute), Waiting: []Waiting{{"tel", "tel"}}}
	w.Check(ctx)
	if st := w.Status(); len(st.Blocked) != 1 || len(st.Findings) != 0 || len(p.snap.Console.Waiting) != 1 {
		t.Errorf("bloqué annoncé en attente : %+v", st.Findings)
	}
	expectAlerts(t, "blocage", got)
	p.snap.Console = &Console{Approval: true, At: now.Add(2 * time.Minute)}
	w.Check(ctx)
	if len(w.Status().Blocked) != 0 {
		t.Error("rétabli dans la console, encore affiché bloqué")
	}
}

// Une lecture en cours peut durer : le blocage n'attend pas.
func TestWatcher_BlockDoesNotWaitForARead(t *testing.T) {
	w, _ := newWatcher(t, &fakeProber{snap: healthy()}, "")
	w.Blocker = &stubBlocker{}
	w.Check(context.Background())
	w.check.Lock()
	defer w.check.Unlock()
	done := make(chan error, 1)
	go func() { _, err := w.Block(context.Background(), "tel"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("blocage en attente de la lecture")
	}
}

func TestWatcher_Connections(t *testing.T) {
	now, on, ctx := t0, false, context.Background()
	path := filepath.Join(t.TempDir(), "n.json")
	p := &fakeProber{snap: healthy()}
	tel := &p.snap.Devices[1]
	w, got := newWatcher(t, p, path)
	setup := func() {
		w.Now, w.Connections = func() time.Time { return now }, func() bool { return on }
	}
	setup()
	pass := func(online bool, after time.Duration) {
		now, tel.Online = now.Add(after), online
		w.Check(ctx)
	}
	pass(false, 0)
	pass(true, time.Hour)
	expectAlerts(t, "option éteinte", got)
	on = true
	pass(true, time.Hour)
	expectAlerts(t, "référence", got)
	pass(false, time.Minute)
	pass(true, time.Minute)
	expectAlerts(t, "coupure d'une minute", got)
	pass(false, time.Minute)
	w, got = newWatcher(t, p, path)
	setup()
	pass(true, 3*time.Minute)
	expectAlerts(t, "retour, après un redémarrage", got, "tel vient de se connecter")
	pass(true, time.Minute)
	expectAlerts(t, "déjà signalé", got)

	// Absent de la liste (bloqué, par exemple), puis revenu.
	all := p.snap.Devices
	p.snap.Devices = all[:1]
	pass(true, time.Minute)
	p.snap.Devices = all
	pass(true, 3*time.Minute)
	expectAlerts(t, "revenu dans la liste", got, "tel vient de se connecter")

	// Ce PC coupé : les autres ne sont pas partis.
	p.snap.Running = false
	pass(false, time.Minute)
	*got = nil
	p.snap.Running = true
	pass(true, time.Hour)
	expectAlerts(t, "retour de ce PC", got)

	if !strings.Contains(connectionAlert(*tel, now).Title, "tel") {
		t.Error("nom absent")
	}
}
