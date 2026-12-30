package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

type fakeSysMon struct{ samples []sysmon.Sample }

func (f fakeSysMon) Latest() (sysmon.Sample, bool) {
	if len(f.samples) == 0 {
		return sysmon.Sample{}, false
	}
	return f.samples[len(f.samples)-1], true
}
func (f fakeSysMon) History() []sysmon.Sample { return f.samples }

type fakeAvailability struct{ st sysmon.AvailabilityStats }

func (f fakeAvailability) Stats() sysmon.AvailabilityStats { return f.st }

type fakeDirSizes struct {
	sizes []sysmon.DirSize
	at    time.Time
}

func (f fakeDirSizes) Sizes() ([]sysmon.DirSize, time.Time) { return f.sizes, f.at }

func TestMonitoringPage(t *testing.T) {
	s := spacesServer(t)
	body := page(t, s, "/admin/monitoring")
	for _, want := range []string{
		"theme-admin",
		`href="/admin/monitoring" class="active"`,
		`hx-get="/admin/monitoring/live"`,
		`hx-get="/admin/monitoring/storage"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page sans %q", want)
		}
	}
}

func TestMonitoringLive(t *testing.T) {
	s := spacesServer(t)
	now := time.Now()
	s.SysMon = fakeSysMon{samples: []sysmon.Sample{
		{At: now.Add(-15 * time.Second), CPUPercent: 10},
		{At: now, CPUPercent: 42.5, Cores: 8, Load: [3]float64{1.5, 1, 0.5},
			Memory:   sysmon.Memory{Total: 16 << 30, Available: 4 << 30, SwapTotal: 4 << 30, SwapFree: 4 << 30},
			NetRxBps: 2048, DiskWriteBps: 1 << 20,
			GPUs: []sysmon.GPU{{Name: "<b>GPU</b>", Util: 30, MemUsedMiB: 1024, MemTotalMiB: 8192, TempC: 50}}},
	}}
	s.Availability = fakeAvailability{st: sysmon.AvailabilityStats{
		CurrentSince: now.Add(-3 * time.Hour), Uptime: 3 * time.Hour,
		Day:       sysmon.Window{Percent: 97.5, Covered: true},
		Week:      sysmon.Window{Percent: 99, Covered: true},
		Month:     sysmon.Window{Percent: 99.9, Covered: false, Since: now.Add(-48 * time.Hour)},
		Starts30d: 4, Longest: 2 * time.Hour,
		Recent: []sysmon.Outage{{From: now.Add(-5 * time.Hour), To: now.Add(-3 * time.Hour)}},
	}}
	rec := get(t, s, "/admin/monitoring/live")
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"42,5 %", "12,0 Go", "16,0 Go", "&lt;b&gt;GPU&lt;/b&gt;", "<polyline", "97,50 %",
		"2 Ko/s", "1,0 Mo/s", "2 h", `hx-get="/admin/monitoring/live"`, "historique incomplet",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment sans %q", want)
		}
	}
	if strings.Contains(body, "<b>GPU</b>") {
		t.Error("nom du GPU non échappé")
	}
}

func TestMonitoringLive_DisabledAndNoGPU(t *testing.T) {
	s := spacesServer(t)
	rec := get(t, s, "/admin/monitoring/live")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Supervision désactivée") {
		t.Errorf("désactivée : %d %s", rec.Code, rec.Body.String())
	}
	s.SysMon = fakeSysMon{samples: []sysmon.Sample{{At: time.Now(), Errors: []string{"stat : non mesuré sur cette plateforme"}}}}
	body := get(t, s, "/admin/monitoring/live").Body.String()
	if !strings.Contains(body, "aucun GPU NVIDIA détecté") {
		t.Error("absence de GPU non dite")
	}
	if !strings.Contains(body, "non mesuré sur cette plateforme") {
		t.Error("erreur de lecture non affichée")
	}
	s.SysMon = fakeSysMon{}
	if body := get(t, s, "/admin/monitoring/live").Body.String(); !strings.Contains(body, "Première mesure") {
		t.Error("avant la première mesure : rien dit")
	}
}

func storageServer(t *testing.T) *Server {
	t.Helper()
	s := spacesServer(t)
	s.AtlasQuota = 512 << 20
	s.DBSizers = []sysmon.DBSizer{
		sysmon.FakeSizer{Result: sysmon.ServerSizes{
			Server:    sysmon.DBServer{Name: "MongoDB local", Role: "en service"},
			Databases: []sysmon.DatabaseSize{{Name: "jarvis", Size: 40 << 30}, {Name: "admin", Size: 1 << 20}},
			DB:        "jarvis",
			Jarvis:    &sysmon.DBStats{Data: 30 << 30, Storage: 35 << 30, Index: 1 << 30, Objects: 1000, Collections: 20, FSUsed: 300 << 30, FSTotal: 1000 << 30},
			Collections: []sysmon.CollectionSize{
				{Name: "jobs_files.chunks", Storage: 30 << 30, Count: 900},
			},
		}},
		sysmon.FakeSizer{Result: sysmon.ServerSizes{
			Server: sysmon.DBServer{Name: "Atlas", Role: "réplique", Cloud: true},
			DB:     "jarvis",
			Jarvis: &sysmon.DBStats{Data: 200 << 20, Index: 56 << 20},
			Note:   "détail par collection indisponible : refusé",
		}},
	}
	return s
}

func TestMonitoringStorage(t *testing.T) {
	s := storageServer(t)
	dir := t.TempDir()
	s.Volumes = []sysmon.Volume{{Name: "Dossier de Jarvis", Path: dir}}
	s.DirSizes = fakeDirSizes{at: time.Now(), sizes: []sysmon.DirSize{{Label: ".jarvis", Bytes: 5 << 30, Files: 12,
		Children: []sysmon.DirSize{{Label: "backups", Bytes: 4 << 30}}}}}
	rec := get(t, s, "/admin/monitoring/storage")
	if rec.Code != http.StatusOK {
		t.Fatalf("code %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"MongoDB local", "en service", "Atlas", "réplique",
		"jobs_files.chunks", "40,0 Go", "admin",
		"700,0 Go",                  // restant local : 1000 − 300 Go
		"256,0 Mo", "quota déclaré", // restant Atlas : 512 − (200 + 56) Mo
		"détail par collection indisponible",
		"Dossier de Jarvis", ".jarvis", "5,0 Go", "backups",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment sans %q", want)
		}
	}
}

func TestMonitoringStorage_ErrorTimeoutAndPending(t *testing.T) {
	old := monitorStorageTimeout
	monitorStorageTimeout = 100 * time.Millisecond
	t.Cleanup(func() { monitorStorageTimeout = old })
	s := spacesServer(t)
	s.DBSizers = []sysmon.DBSizer{
		sysmon.FakeSizer{Result: sysmon.ServerSizes{Server: sysmon.DBServer{Name: "Local"}, Err: "connexion refusée"}},
		blockingSizer{},
		sysmon.FakeSizer{Result: sysmon.ServerSizes{Server: sysmon.DBServer{Name: "Atlas"}, Databases: []sysmon.DatabaseSize{{Name: "jarvis", Size: 1 << 20}}}},
	}
	s.DirSizes = fakeDirSizes{}
	start := time.Now()
	body := get(t, s, "/admin/monitoring/storage").Body.String()
	if time.Since(start) > 3*time.Second {
		t.Errorf("un serveur bloqué a bloqué la page (%s)", time.Since(start))
	}
	for _, want := range []string{"connexion refusée", "délai dépassé", "Atlas", "1,0 Mo", "calcul en cours"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment sans %q", want)
		}
	}
}

// blockingSizer : un serveur qui ne répond jamais et ignore le contexte.
type blockingSizer struct{}

func (blockingSizer) Sizes(context.Context) sysmon.ServerSizes {
	select {}
}

func TestBuildMonitoringStorage(t *testing.T) {
	vol := []sysmon.VolumeUsage{{Volume: sysmon.Volume{Name: "C:"}, Total: 100, Used: 90, Free: 10}}
	v := buildMonitoringStorage([]sysmon.ServerSizes{
		{Server: sysmon.DBServer{Name: "Atlas", Cloud: true}, Jarvis: &sysmon.DBStats{Data: 600, Index: 100}},
	}, 512, vol, nil, time.Time{})
	if len(v.Servers) != 1 || !v.Servers[0].RemainingKnown || v.Servers[0].Remaining != 0 || v.Servers[0].Class != "bad" {
		t.Errorf("quota dépassé : %+v", v.Servers)
	}
	v = buildMonitoringStorage([]sysmon.ServerSizes{
		{Server: sysmon.DBServer{Name: "Atlas", Cloud: true}, Jarvis: &sysmon.DBStats{Data: 600}},
	}, 0, nil, nil, time.Time{})
	if v.Servers[0].RemainingKnown || !strings.Contains(v.Servers[0].RemainingLabel, "quota inconnu") {
		t.Errorf("quota inconnu : %+v", v.Servers[0])
	}
	if !v.DirsPending {
		t.Error("dossiers pas encore mesurés")
	}
	if r, ok := atlasRemaining(&sysmon.DBStats{Data: 100, Index: 50}, 1000); !ok || r != 850 {
		t.Errorf("atlasRemaining = %d %v", r, ok)
	}
	if _, ok := atlasRemaining(nil, 1000); ok {
		t.Error("sans statistiques : inconnu")
	}
}

func TestMonitoringStorage_VolumeWarn(t *testing.T) {
	v := buildMonitoringStorage(nil, 0, []sysmon.VolumeUsage{{Volume: sysmon.Volume{Name: "C:", Path: "/mnt/c"}, Total: 100, Used: 90, Free: 10}}, nil, time.Time{})
	if len(v.Volumes) != 1 || v.Volumes[0].Class != "warn" {
		t.Errorf("volume à 90 %% : %+v", v.Volumes)
	}
}

func TestMonitoringRoutes_GETOnly(t *testing.T) {
	s := spacesServer(t)
	for _, path := range []string{"/admin/monitoring", "/admin/monitoring/live", "/admin/monitoring/storage"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d, veut 405", path, rec.Code)
		}
	}
}

func TestMonitoring_OwnerOnly(t *testing.T) {
	s, mgr, _ := newAuthServer(t)
	member := signIn(t, mgr, "marie@example.test")
	owner := signIn(t, mgr, "julian@example.test")
	if rec := getAs(s, member, "/admin/monitoring"); rec.Code != http.StatusForbidden {
		t.Errorf("membre : %d, veut 403", rec.Code)
	}
	if rec := getAs(s, owner, "/admin/monitoring"); rec.Code != http.StatusOK {
		t.Errorf("propriétaire : %d, veut 200", rec.Code)
	}
}
