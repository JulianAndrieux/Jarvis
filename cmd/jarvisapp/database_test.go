package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/backup"
	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
	"github.com/JulianAndrieux/Jarvis/internal/projectinfo"
)

func TestMongoLocalURI_FlagThenEnvironment(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "MONGO_LOCAL_URI" {
				return v
			}
			return ""
		}
	}
	cases := []struct{ flag, env, want string }{
		{"", "mongodb://127.0.0.1", "mongodb://127.0.0.1"},
		{"mongodb://flag", "mongodb://env", "mongodb://flag"},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := mongoLocalURI(c.flag, env(c.env)); got != c.want {
			t.Errorf("mongoLocalURI(%q, env=%q) = %q, want %q", c.flag, c.env, got, c.want)
		}
	}
}

const (
	atlasURI = "mongodb+srv://atlas"
	localURI = "mongodb://127.0.0.1:27017/?replicaSet=rs0"
)

func pingWith(down ...string) func(context.Context, string) error {
	return func(_ context.Context, uri string) error {
		for _, d := range down {
			if d == uri {
				return errors.New(uri + " injoignable")
			}
		}
		return nil
	}
}

func noState(context.Context) (*dbsync.State, error) { return nil, nil }

func seededState(context.Context) (*dbsync.State, error) {
	return &dbsync.State{SeededAt: time.Now()}, nil
}

func dbCfg(t *testing.T, local string, sync bool) dbConfig {
	return dbConfig{AtlasURI: atlasURI, LocalURI: local, Sync: sync,
		Marker: dbsync.FallbackMarker{Path: filepath.Join(t.TempDir(), "db-fallback.json")}}
}

func TestResolveDatabase_LocalReachable(t *testing.T) {
	cfg := dbCfg(t, localURI, true)
	got, err := resolveDatabase(context.Background(), cfg, pingWith(), seededState)
	if err != nil {
		t.Fatal(err)
	}
	if got.URI != localURI || !got.Local || got.Fallback || !got.Plan.StartReplication || got.Plan.SeedFromAtlas {
		t.Errorf("choix = %+v", got)
	}
	if cfg.Marker.Exists() {
		t.Error("marqueur écrit")
	}
}

func TestResolveDatabase_FirstStartSeeds(t *testing.T) {
	got, err := resolveDatabase(context.Background(), dbCfg(t, localURI, true), pingWith(), noState)
	if err != nil || !got.Plan.SeedFromAtlas || got.URI != localURI {
		t.Errorf("choix = %+v, %v", got, err)
	}
}

func TestResolveDatabase_LocalDownFallsBackToAtlas(t *testing.T) {
	cfg := dbCfg(t, localURI, true)
	got, err := resolveDatabase(context.Background(), cfg, pingWith(localURI), func(context.Context) (*dbsync.State, error) {
		t.Error("état lu sur une base injoignable")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.URI != atlasURI || got.Local || !got.Fallback || got.Plan.StartReplication {
		t.Errorf("choix = %+v", got)
	}
	if !cfg.Marker.Exists() {
		t.Fatal("marqueur de repli absent")
	}
	info, _ := cfg.Marker.Read()
	if !strings.Contains(info.Reason, "injoignable") {
		t.Errorf("raison = %q", info.Reason)
	}
	// Au démarrage suivant, base locale revenue : sauvegarde puis seed.
	got, err = resolveDatabase(context.Background(), cfg, pingWith(), seededState)
	if err != nil || !got.Plan.BackupBeforeSeed || !got.Plan.SeedFromAtlas || !got.Plan.RemoveFallbackMarker {
		t.Errorf("retour : %+v, %v", got, err)
	}
}

// Un état illisible : la base locale n'est pas utilisable (repli), plutôt
// que de la croire vierge et d'écraser ce qu'elle contient.
func TestResolveDatabase_UnreadableStateFallsBack(t *testing.T) {
	got, err := resolveDatabase(context.Background(), dbCfg(t, localURI, true), pingWith(), func(context.Context) (*dbsync.State, error) {
		return nil, errors.New("droits refusés")
	})
	if err != nil || got.URI != atlasURI || !got.Fallback {
		t.Errorf("choix = %+v, %v", got, err)
	}
}

func TestResolveDatabase_NoLocalURI(t *testing.T) {
	cfg := dbCfg(t, "", true)
	got, err := resolveDatabase(context.Background(), cfg, pingWith(), noState)
	if err != nil || got.URI != atlasURI || got.Local || got.Fallback || got.Plan != (dbsync.Plan{}) {
		t.Errorf("choix = %+v, %v", got, err)
	}
	if cfg.Marker.Exists() {
		t.Error("marqueur écrit sans base locale")
	}
}

func TestResolveDatabase_BothDown(t *testing.T) {
	_, err := resolveDatabase(context.Background(), dbCfg(t, localURI, true), pingWith(localURI, atlasURI), noState)
	if err == nil || !strings.Contains(err.Error(), "127.0.0.1") || !strings.Contains(err.Error(), "atlas") {
		t.Errorf("err = %v", err)
	}
}

// Les instances de contrôle (--db-sync=false) : base locale si elle répond,
// jamais de seed ni de marqueur.
func TestResolveDatabase_SyncDisabled(t *testing.T) {
	cfg := dbCfg(t, localURI, false)
	got, err := resolveDatabase(context.Background(), cfg, pingWith(), noState)
	if err != nil || got.URI != localURI || got.Plan.SeedFromAtlas || got.Plan.StartReplication {
		t.Errorf("choix = %+v, %v", got, err)
	}
	got, err = resolveDatabase(context.Background(), cfg, pingWith(localURI), noState)
	if err != nil || got.URI != atlasURI || cfg.Marker.Exists() {
		t.Errorf("repli sans marqueur : %+v, %v", got, err)
	}
}

func TestParseClockFlag(t *testing.T) {
	if h, m, err := backup.ParseClock("22:00"); err != nil || h != 22 || m != 0 {
		t.Errorf("22:00 = %d:%d %v", h, m, err)
	}
}

// Une instance de contrôle ne réplique ni ne sauvegarde jamais, et ne
// touche pas au vrai marqueur de repli.
func TestCheckIsolation_DisablesSyncAndBackup(t *testing.T) {
	for name, argsOf := range map[string]func([]string, string, string, string) []string{
		"essai à blanc":      smokeArgs,
		"relecture visuelle": visualArgs,
	} {
		got := strings.Join(argsOf([]string{"--db-fallback-marker", "/home/x/.jarvis/db-fallback.json", "--backup-upload-cmd", "rclone copyto {file} r:"}, "127.0.0.1:9999", "jobs", "tickets"), " ")
		for _, want := range []string{"--db-sync=false", "--backup=false", "--backup-upload-cmd="} {
			if !strings.Contains(got, want) {
				t.Errorf("%s : options sans %q : %s", name, want, got)
			}
		}
		if strings.Contains(got, "/home/x/.jarvis/db-fallback.json") || strings.Contains(got, "rclone") {
			t.Errorf("%s : options réelles gardées : %s", name, got)
		}
	}
}

func TestReplicationDetail(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	if d, err := replicationDetail(now, dbsync.Status{Running: true, Applied: 12, LastAppliedAt: now.Add(-3 * time.Second)}, false); err != nil || !strings.Contains(d, "à jour") || !strings.Contains(d, "3 s") {
		t.Errorf("à jour : %q, %v", d, err)
	}
	if _, err := replicationDetail(now, dbsync.Status{Running: true, LastError: "Atlas injoignable", LastErrorSince: now.Add(-time.Minute)}, false); err == nil || !strings.Contains(err.Error(), "Atlas injoignable") {
		t.Errorf("erreur : %v", err)
	}
	if _, err := replicationDetail(now, dbsync.Status{}, true); err == nil || !strings.Contains(err.Error(), "base locale injoignable") {
		t.Errorf("repli : %v", err)
	}
}

func TestBackupDetail(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	ok := backup.Status{Hour: 22, LastSuccess: &backup.Result{At: now.Add(-14 * time.Hour), Size: 3 << 20, Uploaded: true}, UploadConfigured: true}
	if d, err := backupDetail(ok); err != nil || !strings.Contains(d, "3.0 Mo") || !strings.Contains(d, "envoyée") {
		t.Errorf("réussie : %q, %v", d, err)
	}
	local := backup.Status{Hour: 22, LastSuccess: &backup.Result{At: now, Size: 10}}
	if d, err := backupDetail(local); err != nil || !strings.Contains(d, "envoi non configuré") {
		t.Errorf("sans envoi : %q, %v", d, err)
	}
	failed := backup.Status{Hour: 22, LastError: "mongodump: connection refused", LastAttemptAt: now}
	if _, err := backupDetail(failed); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("échec : %v", err)
	}
	upFail := backup.Status{Hour: 22, LastSuccess: &backup.Result{At: now, UploadError: "quota"}, UploadConfigured: true}
	if _, err := backupDetail(upFail); err == nil || !strings.Contains(err.Error(), "quota") {
		t.Errorf("envoi en échec : %v", err)
	}
}

func nodeByID(d projectinfo.Diagram, id string) *projectinfo.Node {
	for i := range d.Nodes {
		if d.Nodes[i].ID == id {
			return &d.Nodes[i]
		}
	}
	return nil
}

func hasEdge(d projectinfo.Diagram, from, to string) bool {
	for _, e := range d.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	return false
}

type fakeSyncStatus struct{ st dbsync.Status }

func (f fakeSyncStatus) Status() dbsync.Status { return f.st }

type fakeBackupStatus struct{ st backup.Status }

func (f fakeBackupStatus) Status() backup.Status { return f.st }

func TestBuildInfra_LocalDatabaseWithReplica(t *testing.T) {
	s := &Server{DBSync: fakeSyncStatus{dbsync.Status{Running: true, LastAppliedAt: time.Now()}}, Backups: fakeBackupStatus{backup.Status{Hour: 22}}}
	d := s.buildInfra(InfraConfig{MongoDB: "jarvis", DBLocal: true})
	if n := nodeByID(d, "mongo"); n == nil || n.Title != "MongoDB local" {
		t.Errorf("nœud mongo = %+v", n)
	}
	atlas := nodeByID(d, "atlas")
	if atlas == nil || atlas.Title != "Atlas (réplique)" {
		t.Fatalf("nœud atlas = %+v", atlas)
	}
	if st := atlas.Check(context.Background()); st.Health != projectinfo.Up {
		t.Errorf("état de la réplique = %+v", st)
	}
	if b := nodeByID(d, "backups"); b == nil || !strings.Contains(b.Title, "22:00") {
		t.Errorf("nœud sauvegardes = %+v", b)
	}
	if !hasEdge(d, "mongo", "atlas") || !hasEdge(d, "mongo", "backups") {
		t.Errorf("arêtes = %+v", d.Edges)
	}
}

func TestBuildInfra_Fallback(t *testing.T) {
	s := &Server{}
	d := s.buildInfra(InfraConfig{MongoDB: "jarvis", DBFallback: true})
	if n := nodeByID(d, "mongo"); n == nil || n.Title != "MongoDB Atlas (repli)" {
		t.Errorf("nœud mongo = %+v", n)
	}
	atlas := nodeByID(d, "atlas")
	if atlas == nil {
		t.Fatal("nœud de réplique absent")
	}
	if st := atlas.Check(context.Background()); st.Health == projectinfo.Up || !strings.Contains(st.Detail, "base locale injoignable") {
		t.Errorf("réplique pendant le repli = %+v", st)
	}
}

func TestBuildInfra_WithoutLocalDatabaseUnchanged(t *testing.T) {
	d := (&Server{}).buildInfra(InfraConfig{MongoDB: "jarvis"})
	if n := nodeByID(d, "mongo"); n == nil || n.Title != "MongoDB Atlas" {
		t.Errorf("nœud mongo = %+v", n)
	}
	if nodeByID(d, "atlas") != nil || nodeByID(d, "backups") != nil {
		t.Error("nœuds de la base locale sans base locale")
	}
}

// mongod démarre après Jarvis : attendu, sans retarder l'autre base.
func TestPatientPing_WaitsForTheLocalDatabaseOnly(t *testing.T) {
	calls := map[string]int{}
	ping := func(_ context.Context, uri string) error {
		calls[uri]++
		if uri == "local" && calls[uri] >= 3 {
			return nil
		}
		return errors.New("injoignable")
	}
	p := patientPing(ping, "local", time.Second, time.Millisecond)
	if err := p(context.Background(), "local"); err != nil || calls["local"] != 3 {
		t.Errorf("local : %v après %d essais", err, calls["local"])
	}
	if err := p(context.Background(), "atlas"); err == nil || calls["atlas"] != 1 {
		t.Errorf("atlas : %v après %d essais", err, calls["atlas"])
	}
}

func TestSplitNames(t *testing.T) {
	if got := splitNames(" jobs, ,jobs_files.files"); len(got) != 2 || got[1] != "jobs_files.files" {
		t.Errorf("splitNames = %q", got)
	}
}
