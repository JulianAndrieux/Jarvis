package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/features"
	"github.com/JulianAndrieux/Jarvis/internal/netwatch"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

type stubNetwork struct {
	snap netwatch.Snapshot
	err  error
}

func (s *stubNetwork) Snapshot(context.Context) (netwatch.Snapshot, error) { return s.snap, s.err }

func testNetwork() *stubNetwork {
	return &stubNetwork{snap: netwatch.Snapshot{Running: true, AutoUp: true, Devices: []netwatch.Device{
		{ID: "a", Name: "pc", Self: true, OS: "windows", Routes: []string{"192.168.1.0/24"}},
		{ID: "b", Name: "iphone", OS: "iOS", Created: time.Now(), KeyExpiry: time.Now().AddDate(0, 6, 0)},
	}}}
}

func turnNetworkOn(t *testing.T, s *Server) {
	t.Helper()
	s.Features = openFeatures("")
	if err := s.Features.Set(features.Network, true); err != nil {
		t.Fatal(err)
	}
}

func newNetworkServer(t *testing.T) *Server {
	t.Helper()
	s := spacesServer(t)
	s.Network = &netwatch.Watcher{Prober: testNetwork()}
	s.Network.Check(context.Background())
	turnNetworkOn(t, s)
	return s
}

const tailnetPeer = "100.119.126.105:1"

// Option éteinte : ni page, ni lien, comme avant.
func TestNetwork_OffByDefault(t *testing.T) {
	s := newNetworkServer(t)
	if !strings.Contains(getFrom(s, "/notes", tailnetPeer).Body.String(), `href="/network"`) {
		t.Error("lien absent, option allumée")
	}
	s.Features = openFeatures("") // état de départ : tout est éteint
	if rec := getFrom(s, "/network", tailnetPeer); rec.Code != http.StatusNotFound {
		t.Errorf("code %d, veut 404", rec.Code)
	}
	if strings.Contains(getFrom(s, "/notes", tailnetPeer).Body.String(), `href="/network"`) {
		t.Error("lien Réseau affiché, option éteinte")
	}
	srv := &Server{Features: openFeatures("")}
	w := wireNetwork(srv, networkFlags{}, nil, false)
	if w.Enabled() {
		t.Error("surveillance active, option éteinte")
	}
	srv.Features.Set(features.Network, true)
	if !w.Enabled() {
		t.Error("surveillance inactive, option allumée")
	}
}

func TestNetwork_Page(t *testing.T) {
	s := newNetworkServer(t)
	body := getFrom(s, "/network", tailnetPeer).Body.String()
	for _, want := range []string{`href="/network" class="active"`, "iphone", "nouveau", "192.168.1.0/24", "points à corriger", "s&#39;ouvre sans connexion", "entre sans ton accord", "ne voit pas d'ici les règles"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	if rec := getFrom(s, "/network", "192.168.1.9:1"); rec.Code != http.StatusForbidden {
		t.Errorf("réseau local : code %d, veut 403", rec.Code)
	}
}

func TestNetwork_CheckShowsFailureAndKeepsLastState(t *testing.T) {
	s := newNetworkServer(t)
	s.Network.Prober.(*stubNetwork).err = errors.New("panne <b>")
	req := httptest.NewRequest(http.MethodPost, "/network/check", nil)
	req.RemoteAddr = tailnetPeer
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code %d", rec.Code)
	}
	body := getFrom(s, "/network", tailnetPeer).Body.String()
	if !strings.Contains(body, "peut être dépassé") || !strings.Contains(body, "iphone") || strings.Contains(body, "panne <b>") {
		t.Error("échec non signalé, dernier état perdu ou texte non échappé")
	}
}

func TestNetwork_OwnerOnly(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	s.Network = &netwatch.Watcher{Prober: testNetwork()}
	turnNetworkOn(t, s)
	member, owner := signIn(t, mgr, "marie@example.test"), signIn(t, mgr, "julian@example.test")
	if rec := getAs(s, member, "/network"); rec.Code != http.StatusForbidden {
		t.Errorf("membre : code %d", rec.Code)
	}
	if strings.Contains(getAs(s, member, "/notes").Body.String(), `href="/network"`) {
		t.Error("lien montré à un membre")
	}
	if rec := getAs(s, owner, "/network"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `href="/network"`) {
		t.Errorf("propriétaire : code %d", rec.Code)
	}
}

func TestNetworkNotifier_OwnerOnlySecurity(t *testing.T) {
	st := notify.NewFakeStore()
	networkNotifier(&notify.Service{Store: st})(netwatch.Alert{Title: "Nouvel appareil", Body: "x"})
	evs, err := st.For(tenancy.LocalScope()).Recent(context.Background(), 5)
	if err != nil || len(evs) != 1 || !evs[0].OwnerOnly || evs[0].Kind.Category() != notify.CatSecurity || evs[0].Link != "/network" {
		t.Errorf("%+v %v", evs, err)
	}
}

func TestNetwork_PageWithConsole(t *testing.T) {
	s := newNetworkServer(t)
	s.Network.Prober.(*stubNetwork).snap.Console = &netwatch.Console{OpenAll: true, At: time.Now(),
		Events: []netwatch.Event{{ID: "1", At: time.Now(), Who: "moi", What: "réglage <b>"}}}
	s.Network.Check(context.Background())
	body := getFrom(s, "/network", tailnetPeer).Body.String()
	for _, want := range []string{"Tous tes appareils ont accès à tout", "Changements des 14 derniers jours", "réglage &lt;b&gt;", "Console lue le"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
}

// Une clé illisible se voit : pas de retour silencieux au client seul.
func TestWireNetwork_ConsoleKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.json")
	srv := &Server{Features: openFeatures("")}
	if _, ok := wireNetwork(srv, networkFlags{API: path}, nil, false).Prober.(netwatch.CLI); !ok {
		t.Error("sans clé : la console ne doit pas être lue")
	}
	for _, body := range []string{"{", `{"client_id":"a","client_secret":"b"}`} {
		os.WriteFile(path, []byte(body), 0o600)
		if _, ok := wireNetwork(srv, networkFlags{API: path}, nil, false).Prober.(*netwatch.WithConsole); !ok {
			t.Errorf("clé %q ignorée en silence", body)
		}
	}
}

type stubBlocker struct {
	ids []string
	err error
}

func (b *stubBlocker) Block(_ context.Context, id string) error {
	b.ids = append(b.ids, id)
	return b.err
}

func TestNetworkBlock(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	b := &stubBlocker{}
	s.Network = &netwatch.Watcher{Prober: testNetwork(), Blocker: b}
	s.Network.Check(context.Background())
	turnNetworkOn(t, s)
	member, owner := signIn(t, mgr, "marie@example.test"), signIn(t, mgr, "julian@example.test")
	form := url.Values{"id": {"b"}}
	const button = `action="/network/block"`

	// Option éteinte : ni bouton, ni geste.
	if strings.Contains(getAs(s, owner, "/network").Body.String(), button) || postAs(s, owner, "/network/block", form).Code != http.StatusNotFound {
		t.Error("blocage possible, option éteinte")
	}
	s.Features.Set(features.NetworkBlock, true)
	if n := strings.Count(getAs(s, owner, "/network").Body.String(), button); n != 1 {
		t.Errorf("%d bouton(s), veut 1 (jamais pour ce PC)", n)
	}
	if rec := postAs(s, member, "/network/block", form); rec.Code != http.StatusForbidden || len(b.ids) != 0 {
		t.Errorf("membre : code %d, %q", rec.Code, b.ids)
	}
	b.err = errors.New("panne <b>")
	if rec := postAs(s, owner, "/network/block", form); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "iphone n&#39;est pas bloqué : panne &lt;b&gt;") {
		t.Errorf("échec : code %d", rec.Code)
	}
	b.err = nil
	if rec := postAs(s, owner, "/network/block", form); rec.Code != http.StatusSeeOther {
		t.Errorf("code %d", rec.Code)
	}
	body := getAs(s, owner, "/network").Body.String()
	if !strings.Contains(body, "iphone est bloqué") || strings.Contains(body, button) {
		t.Error("blocage non affiché, ou bouton encore là")
	}
}

// Sans connexion, n'importe quel appareil pourrait couper les autres.
func TestNetworkBlock_NeedsLogin(t *testing.T) {
	s := newNetworkServer(t)
	b := &stubBlocker{}
	s.Network.Blocker = b
	s.Features.Set(features.NetworkBlock, true)
	req := httptest.NewRequest(http.MethodPost, "/network/block", strings.NewReader("id=b"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = tailnetPeer
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || len(b.ids) != 0 {
		t.Errorf("code %d, %q", rec.Code, b.ids)
	}
}

func TestNetworkBlock_MissingKeyIsSaid(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	s.Network = &netwatch.Watcher{Prober: testNetwork(), Blocker: &netwatch.Blocker{Path: filepath.Join(t.TempDir(), "x")}}
	s.Network.Check(context.Background())
	turnNetworkOn(t, s)
	s.Features.Set(features.NetworkBlock, true)
	body := getAs(s, signIn(t, mgr, "julian@example.test"), "/network").Body.String()
	if !strings.Contains(body, "clé de blocage sera installée") || strings.Contains(body, `action="/network/block"`) {
		t.Error("clé absente passée sous silence")
	}
}
