package calendar

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// icsServer : un faux serveur d'agendas en https. Il sert body (ou le
// code status) sous un chemin qui joue le rôle du jeton secret.
type icsServer struct {
	srv    *httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	status int
	body   []byte
	ua     string
}

const token = "private-feedcafe0123456789"

func newICSServer(t *testing.T, body []byte) *icsServer {
	t.Helper()
	s := &icsServer{status: 200, body: body}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		s.mu.Lock()
		defer s.mu.Unlock()
		s.ua = r.Header.Get("User-Agent")
		if r.URL.Path != "/"+token+"/basic.ics" {
			http.NotFound(w, r)
			return
		}
		if s.status != 200 {
			w.WriteHeader(s.status)
			return
		}
		w.Header().Set("Content-Type", "text/calendar")
		w.Write(s.body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *icsServer) url() string { return s.srv.URL + "/" + token + "/basic.ics" }

func (s *icsServer) set(status int, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.body = status, body
}

// logs : journal capturé.
type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) log(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
}

func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

var serviceNow = time.Date(2026, 11, 17, 12, 0, 0, 0, paris)

func newService(t *testing.T, srv *icsServer, lg *logs) *Service {
	t.Helper()
	s := &Service{
		ConfigPath: filepath.Join(t.TempDir(), "calendar.json"),
		Key:        testKey(t),
		Now:        func() time.Time { return serviceNow },
		Location:   paris,
	}
	if srv != nil {
		s.Client = srv.srv.Client()
	}
	if lg != nil {
		s.Log = lg.log
	}
	return s
}

func TestService_RefreshKeepsEventsInMemory(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := newService(t, srv, nil)
	if s.Configured() {
		t.Fatal("configuré sans agenda")
	}
	if err := s.AddSource(context.Background(), "Perso", srv.url()); err != nil {
		t.Fatal(err)
	}
	if !s.Configured() {
		t.Fatal("pas configuré après ajout")
	}
	s.Refresh(context.Background())
	evs := s.Between(serviceNow, serviceNow.AddDate(0, 0, 7))
	if len(evs) != 3 || evs[0].Title != "Dentiste, contrôle annuel" || evs[0].Calendar != "Perso" {
		t.Fatalf("événements = %+v", evs)
	}
	st := s.Status()
	if !st.Configured || len(st.Sources) != 1 || st.Sources[0].Events != 3 || st.Sources[0].Error != "" ||
		st.Sources[0].LastOK.IsZero() || st.Sources[0].Name != "Perso" || strings.Contains(st.Sources[0].Masked, token) {
		t.Fatalf("état = %+v", st)
	}
	if !strings.HasPrefix(srv.ua, "Jarvis-calendar/") {
		t.Errorf("User-Agent = %q", srv.ua)
	}
	// Rien n'est écrit sur disque à part la configuration.
	entries, _ := os.ReadDir(filepath.Dir(s.ConfigPath))
	if len(entries) != 1 {
		t.Errorf("fichiers : %v", entries)
	}
	// Une instance neuve relit la configuration chiffrée.
	s2 := &Service{ConfigPath: s.ConfigPath, Key: s.Key, Client: s.Client, Now: s.Now, Location: paris}
	s2.Refresh(context.Background())
	if len(s2.Between(serviceNow, serviceNow.AddDate(0, 0, 7))) != 3 {
		t.Error("une nouvelle instance ne relit pas l'agenda")
	}
}

func TestService_ErrorKeepsLastEvents(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := newService(t, srv, nil)
	if err := s.AddSource(context.Background(), "Perso", srv.url()); err != nil {
		t.Fatal(err)
	}
	s.Refresh(context.Background())
	srv.set(500, nil)
	s.Refresh(context.Background())
	if len(s.Between(serviceNow, serviceNow.AddDate(0, 0, 7))) != 3 {
		t.Error("événements perdus après une erreur")
	}
	st := s.Status().Sources[0]
	if !strings.Contains(st.Error, "500") || st.LastOK.IsZero() {
		t.Errorf("état = %+v", st)
	}
	// Une page qui n'est pas un agenda est une erreur, pas un agenda vide.
	srv.set(200, []byte("<html>connexion requise</html>"))
	s.Refresh(context.Background())
	if st := s.Status().Sources[0]; st.Error == "" || st.Events != 3 {
		t.Errorf("page HTML : %+v", st)
	}
	srv.set(200, readFixture(t, "allday.ics"))
	s.Refresh(context.Background())
	if st := s.Status().Sources[0]; st.Error != "" {
		t.Errorf("erreur gardée après un succès : %+v", st)
	}
}

func TestService_ErrorsNeverContainURL(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	lg := &logs{}
	s := newService(t, srv, lg)
	if err := s.AddSource(context.Background(), "Perso", srv.url()); err != nil {
		t.Fatal(err)
	}
	srv.srv.Close() // erreur réseau : *url.Error contient l'adresse complète
	s.Refresh(context.Background())
	st := s.Status().Sources[0]
	if st.Error == "" {
		t.Fatal("pas d'erreur")
	}
	if strings.Contains(st.Error, token) || strings.Contains(lg.all(), token) {
		t.Errorf("le jeton fuit :\nétat : %s\njournal : %s", st.Error, lg.all())
	}
	// Code HTTP en erreur : même chose.
	srv2 := newICSServer(t, nil)
	srv2.set(403, nil)
	lg2 := &logs{}
	s2 := newService(t, srv2, lg2)
	s2.AddSource(context.Background(), "Perso", srv2.url())
	s2.Refresh(context.Background())
	if e := s2.Status().Sources[0].Error; e == "" || strings.Contains(e, token) || strings.Contains(lg2.all(), token) {
		t.Errorf("403 : %q / %q", e, lg2.all())
	}
}

func TestService_AddSource_RejectsHTTP(t *testing.T) {
	s := newService(t, nil, nil)
	for _, u := range []string{"http://example.org/a.ics", "webcal://example.org/a.ics", ""} {
		if err := s.AddSource(context.Background(), "Perso", u); err == nil {
			t.Errorf("%q accepté", u)
		}
	}
	if _, err := os.Stat(s.ConfigPath); err == nil {
		t.Error("une configuration a été écrite")
	}
	if s.Configured() {
		t.Error("configuré après un refus")
	}
}

func TestService_RemoveSource(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := newService(t, srv, nil)
	s.AddSource(context.Background(), "Perso", srv.url())
	s.AddSource(context.Background(), "Autre", srv.srv.URL+"/autre.ics") // 404
	s.Refresh(context.Background())
	if err := s.RemoveSource(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); len(st.Sources) != 1 || st.Sources[0].Name != "Autre" {
		t.Fatalf("état = %+v", st)
	}
	if len(s.Between(serviceNow, serviceNow.AddDate(0, 0, 7))) != 0 {
		t.Error("les événements d'un agenda retiré restent")
	}
	if err := s.RemoveSource(context.Background(), 5); err == nil {
		t.Error("retrait d'un agenda inexistant accepté")
	}
}

func TestService_NoConfigNoRequest(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := &Service{Client: srv.srv.Client(), Key: testKey(t), Now: func() time.Time { return serviceNow }, Interval: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	s.Run(ctx)
	s.Refresh(context.Background())
	if srv.hits.Load() != 0 {
		t.Errorf("%d requête(s) sans configuration", srv.hits.Load())
	}
	if s.Configured() {
		t.Error("configuré sans chemin")
	}
	if err := s.AddSource(context.Background(), "Perso", srv.url()); err == nil {
		t.Error("ajout accepté sans chemin de configuration")
	}
}

func TestService_SizeLimit(t *testing.T) {
	big := []byte("BEGIN:VCALENDAR\n" + strings.Repeat("X-PAD:"+strings.Repeat("a", 100)+"\n", 200) + "END:VCALENDAR\n")
	srv := newICSServer(t, big)
	s := newService(t, srv, nil)
	s.MaxBytes = 1000
	s.AddSource(context.Background(), "Perso", srv.url())
	s.Refresh(context.Background())
	if e := s.Status().Sources[0].Error; !strings.Contains(e, "volumineux") {
		t.Errorf("erreur = %q", e)
	}
}

func TestService_Between(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := newService(t, srv, nil)
	s.AddSource(context.Background(), "Perso", srv.url())
	s.Refresh(context.Background())
	evs := s.Between(time.Date(2026, 11, 20, 0, 0, 0, 0, paris), time.Date(2026, 11, 21, 0, 0, 0, 0, paris))
	if len(evs) != 1 || evs[0].Title != "Appel avec l'assurance" {
		t.Fatalf("fenêtre : %+v", evs)
	}
	evs[0].Title = "modifié"
	if s.Between(time.Date(2026, 11, 20, 0, 0, 0, 0, paris), time.Date(2026, 11, 21, 0, 0, 0, 0, paris))[0].Title == "modifié" {
		t.Error("Between rend la mémoire du service, pas une copie")
	}
	// Hors de la fenêtre développée (−7 j / +60 j) : rien.
	if evs := s.Between(serviceNow.AddDate(1, 0, 0), serviceNow.AddDate(1, 1, 0)); len(evs) != 0 {
		t.Errorf("au-delà de la fenêtre : %+v", evs)
	}
}

func TestService_RunRefreshesOnIntervalAndKick(t *testing.T) {
	srv := newICSServer(t, readFixture(t, "google_basic.ics"))
	s := newService(t, srv, nil)
	s.AddSource(context.Background(), "Perso", srv.url())
	s.Interval = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for srv.hits.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if srv.hits.Load() < 3 {
		t.Fatalf("%d passage(s)", srv.hits.Load())
	}

	// Ajouter un agenda déclenche une lecture sans attendre l'intervalle.
	srv2 := newICSServer(t, readFixture(t, "allday.ics"))
	s.Interval = time.Hour
	s.Client = srv2.srv.Client()
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	time.Sleep(20 * time.Millisecond)
	if err := s.AddSource(context.Background(), "Fêtes", srv2.url()); err != nil {
		t.Fatal(err)
	}
	for srv2.hits.Load() == 0 && time.Now().Before(deadline.Add(5*time.Second)) {
		time.Sleep(5 * time.Millisecond)
	}
	if srv2.hits.Load() == 0 {
		t.Error("l'ajout n'a pas déclenché de lecture")
	}
}
