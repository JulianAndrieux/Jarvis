package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/deploy"
)

// Sécu relecture-visuelle-env-hote-code-non-rel : chaque instance de
// contrôle a sa base jetable — un mongod lancé par Jarvis, joint par un
// socket Unix, jamais la vraie base.

// fakeMongod écrit un faux mongod qui note ses arguments, son
// environnement et son pid dans logDir, puis attend.
func fakeMongod(t *testing.T, body string) (bin, logDir string) {
	t.Helper()
	logDir = t.TempDir()
	bin = filepath.Join(t.TempDir(), "mongod")
	if body == "" {
		body = "exec sleep 60"
	}
	script := "#!/bin/sh\necho $$ > " + logDir + "/pid\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + logDir + "/args; done\nenv > " + logDir + "/env\n" + body + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logDir
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
			return
		}
	}
	t.Fatalf("%s jamais écrit", path)
}

func pidOf(t *testing.T, logDir string) int {
	t.Helper()
	waitFile(t, filepath.Join(logDir, "env")) // écrit en dernier
	pid, err := strconv.Atoi(readLines(t, filepath.Join(logDir, "pid"))[0])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func dead(pid int) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
	}
	return false
}

func readyOK(context.Context, string) error { return nil }

func hasSeq(args []string, seq ...string) bool {
	for i := 0; i+len(seq) <= len(args); i++ {
		if strings.Join(args[i:i+len(seq)], "\x00") == strings.Join(seq, "\x00") {
			return true
		}
	}
	return false
}

func TestStartScratchMongo_Args(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://u:s3cr3t@atlas/")
	t.Setenv("MONGO_LOCAL_URI", "mongodb://127.0.0.1:27017/")
	bin, logDir := fakeMongod(t, "")
	dbDir, sockDir := t.TempDir(), t.TempDir()
	m, err := startScratchMongo(context.Background(), bin, dbDir, sockDir, readyOK)
	if err != nil {
		t.Fatal(err)
	}
	pid := pidOf(t, logDir)
	waitFile(t, filepath.Join(logDir, "env"))
	args := readLines(t, filepath.Join(logDir, "args"))
	port := ""
	for i, a := range args {
		if a == "--port" && i+1 < len(args) {
			port = args[i+1]
		}
	}
	if _, err := strconv.Atoi(port); err != nil {
		t.Fatalf("port = %q (%q)", port, args)
	}
	for _, seq := range [][]string{{"--dbpath", dbDir}, {"--unixSocketPrefix", sockDir}, {"--bind_ip", "127.0.0.1"}} {
		if !hasSeq(args, seq...) {
			t.Errorf("arguments sans %q : %q", seq, args)
		}
	}
	for _, kv := range readLines(t, filepath.Join(logDir, "env")) {
		if strings.HasPrefix(kv, "MONGO_") {
			t.Errorf("environnement du mongod : %q", kv)
		}
	}
	if want := "mongodb://" + url.PathEscape(filepath.Join(sockDir, "mongodb-"+port+".sock")); m.URI != want {
		t.Errorf("URI = %q, attendu %q", m.URI, want)
	}
	m.Stop()
	if !dead(pid) {
		t.Error("mongod encore vivant après Stop")
	}
}

func TestStartScratchMongo_MissingBinary(t *testing.T) {
	_, err := startScratchMongo(context.Background(), "/nulle/part/mongod", t.TempDir(), t.TempDir(), readyOK)
	if err == nil || !strings.Contains(err.Error(), "mongod") || !strings.Contains(err.Error(), "--check-mongod") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartScratchMongo_NotReady(t *testing.T) {
	old := scratchReadyTimeout
	scratchReadyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { scratchReadyTimeout = old })
	bin, logDir := fakeMongod(t, "")
	_, err := startScratchMongo(context.Background(), bin, t.TempDir(), t.TempDir(), func(context.Context, string) error { return errors.New("pas encore") })
	if err == nil || !strings.Contains(err.Error(), "pas encore") {
		t.Fatalf("err = %v", err)
	}
	if !dead(pidOf(t, logDir)) {
		t.Error("mongod encore vivant après l'échec")
	}
}

// Un mongod qui s'arrête au démarrage : l'erreur porte sa sortie.
func TestStartScratchMongo_Exits(t *testing.T) {
	bin, _ := fakeMongod(t, "echo 'boom: dbpath verrouillé'; exit 3")
	_, err := startScratchMongo(context.Background(), bin, t.TempDir(), t.TempDir(), func(context.Context, string) error { return errors.New("pas encore") })
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartScratchMongo_Real(t *testing.T) {
	if testing.Short() {
		t.Skip("mongod réel : pas en -short")
	}
	bin, err := exec.LookPath("mongod")
	if err != nil {
		t.Skip("mongod absent")
	}
	dir, err := os.MkdirTemp("", "jchk-t-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	os.MkdirAll(filepath.Join(dir, "db"), 0o700)
	os.MkdirAll(filepath.Join(dir, "s"), 0o700)
	m, err := startScratchMongo(context.Background(), bin, filepath.Join(dir, "db"), filepath.Join(dir, "s"), pingMongo)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	if err := pingMongo(context.Background(), m.URI); err != nil {
		t.Errorf("ping %s : %v", m.URI, err)
	}
}

// Le relais de l'hôte : Chrome et les sondes joignent l'instance enfermée
// sans réseau par une adresse locale ; l'en-tête Host reste celui de la
// requête (webguard l'accepte : bouclage).
func TestServeSocketProxy(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "app.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Host+" "+r.URL.Path)
	}))
	addr, err := deploy.FreeAddr()
	if err != nil {
		t.Fatal(err)
	}
	stop, err := serveSocketProxy(addr, sock)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != addr+" /x" {
		t.Errorf("réponse = %d %q", resp.StatusCode, body)
	}
	stop()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	if resp, err := client.Get("http://" + addr + "/x"); err == nil {
		resp.Body.Close()
		t.Error("le relais répond encore après stop")
	}
}

// Instance pas encore à l'écoute : le relais coupe la connexion (une
// erreur, que l'essai à blanc réessaie) au lieu de répondre 502 (un échec
// de l'essai).
func TestServeSocketProxy_BackendDownIsConnectionError(t *testing.T) {
	addr, err := deploy.FreeAddr()
	if err != nil {
		t.Fatal(err)
	}
	stop, err := serveSocketProxy(addr, filepath.Join(t.TempDir(), "absent.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if resp, err := http.Get("http://" + addr + "/"); err == nil {
		resp.Body.Close()
		t.Fatalf("réponse %d au lieu d'une erreur de connexion", resp.StatusCode)
	}
}

func TestStartCheckSite(t *testing.T) {
	t.Setenv("MONGO_URI", "mongodb+srv://u:s3cr3t@atlas/")
	old := scratchReady
	scratchReady = readyOK
	t.Cleanup(func() { scratchReady = old })
	bin, logDir := fakeMongod(t, "")
	site, err := startCheckSite(context.Background(), bin)
	if err != nil {
		t.Fatal(err)
	}
	pid := pidOf(t, logDir)
	if fi, err := os.Stat(site.Dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dossier : %v %v", fi, err)
	}
	if len(site.Dir)+len("/mongodb-65535.sock") >= 100 {
		t.Errorf("chemin des sockets trop long : %q", site.Dir)
	}
	if site.Socket != filepath.Join(site.Dir, "app.sock") {
		t.Errorf("socket = %q", site.Socket)
	}
	if host, port, err := net.SplitHostPort(site.Addr); err != nil || host != "127.0.0.1" || port == "" {
		t.Errorf("adresse = %q", site.Addr)
	}
	if site.MongoURI == "" || strings.Contains(site.MongoURI, "s3cr3t") || !strings.Contains(site.MongoURI, url.PathEscape(site.Dir)) {
		t.Errorf("URI = %q", site.MongoURI)
	}
	// Les données du mongod ne sont pas dans le dossier ouvert à l'instance.
	args := readLines(t, filepath.Join(logDir, "args"))
	for i, a := range args {
		if a == "--dbpath" && i+1 < len(args) && strings.HasPrefix(args[i+1], site.Dir) {
			t.Errorf("données du mongod dans le dossier du site : %q", args[i+1])
		}
	}
	if tg := site.target(); tg.Addr != site.Addr || tg.Socket != site.Socket || tg.MongoURI != site.MongoURI {
		t.Errorf("target = %+v", tg)
	}
	site.Stop()
	if _, err := os.Stat(site.Dir); !os.IsNotExist(err) {
		t.Errorf("dossier non supprimé : %v", err)
	}
	if !dead(pid) {
		t.Error("mongod encore vivant")
	}
}

func TestStartCheckSite_ShortSocketPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("x", 110))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	bin, _ := fakeMongod(t, "")
	if site, err := startCheckSite(context.Background(), bin); err == nil {
		site.Stop()
		t.Fatal("chemin trop long accepté")
	} else if !strings.Contains(err.Error(), "socket") {
		t.Errorf("err = %v", err)
	}
}
