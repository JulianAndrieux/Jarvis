package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/deploy"
	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
)

// Sécu relecture-visuelle-env-hote-code-non-rel : une instance de contrôle
// (essai à blanc, relecture visuelle) lance du code qu'aucun humain n'a
// validé. Elle n'a ni l'URI d'Atlas, ni celle de la base locale, ni le
// réseau : son « site » lui donne une base jetable (un mongod lancé par
// Jarvis, joint par un socket Unix) et un relais local vers le socket où
// elle écoute.

// checkTarget : ce que les options d'une instance de contrôle désignent.
type checkTarget struct {
	Addr     string // adresse du relais, annoncée par --addr
	Socket   string // --listen-socket
	MongoURI string // --mongo-uri : la base jetable
}

// checkSite : le site d'une instance de contrôle. Dir (0700) ne contient
// que des sockets : c'est le seul dossier qu'elle peut écrire hors de
// /tmp ; les données du mongod sont ailleurs, hors de sa portée.
type checkSite struct {
	Dir, Socket, Addr, MongoURI string
	stops                       []func()
}

func (s *checkSite) target() checkTarget {
	return checkTarget{Addr: s.Addr, Socket: s.Socket, MongoURI: s.MongoURI}
}

// Stop arrête relais et mongod (ordre inverse du démarrage) et efface les
// dossiers.
func (s *checkSite) Stop() {
	for i := len(s.stops) - 1; i >= 0; i-- {
		s.stops[i]()
	}
	s.stops = nil
}

// maxSocketDir : longueur maximale du dossier des sockets (sun_path : 108
// octets, nom du socket de mongod compris).
const maxSocketDir = 100 - len("/mongodb-65535.sock")

// scratchReady : la sonde de la base jetable (remplacée en test).
var scratchReady = pingMongo

// startCheckSite prépare le site d'une instance de contrôle : dossier des
// sockets, mongod jetable (binaire mongod, "" : celui du PATH), relais sur
// un port libre de 127.0.0.1 vers Dir/app.sock.
func startCheckSite(ctx context.Context, mongod string) (_ *checkSite, err error) {
	site := &checkSite{}
	defer func() {
		if err != nil {
			site.Stop()
		}
	}()
	dir, err := os.MkdirTemp("", "jchk-")
	if err != nil {
		return nil, fmt.Errorf("site de contrôle : %w", err)
	}
	site.stops = append(site.stops, func() { os.RemoveAll(dir) })
	if len(dir) >= maxSocketDir {
		return nil, fmt.Errorf("site de contrôle : chemin des sockets trop long (%s, %d octets au plus : TMPDIR plus court)", dir, maxSocketDir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("site de contrôle : %w", err)
	}
	dbDir, err := os.MkdirTemp("", "jchk-db-")
	if err != nil {
		return nil, fmt.Errorf("site de contrôle : %w", err)
	}
	site.stops = append(site.stops, func() { os.RemoveAll(dbDir) })
	m, err := startScratchMongo(ctx, mongod, dbDir, dir, scratchReady)
	if err != nil {
		return nil, err
	}
	site.stops = append(site.stops, m.Stop)
	site.Dir, site.Socket, site.MongoURI = dir, filepath.Join(dir, "app.sock"), m.URI
	if site.Addr, err = deploy.FreeAddr(); err != nil {
		return nil, err
	}
	stop, err := serveSocketProxy(site.Addr, site.Socket)
	if err != nil {
		return nil, err
	}
	site.stops = append(site.stops, stop)
	return site, nil
}

// scratchMongo : un mongod jetable.
type scratchMongo struct {
	URI  string
	cmd  *exec.Cmd
	done chan struct{}
}

// scratchReadyTimeout : délai de démarrage d'un mongod jetable.
var scratchReadyTimeout = 30 * time.Second

// startScratchMongo lance bin ("" : mongod du PATH) sur dbDir, avec son
// socket dans sockDir, environnement de base seulement (safecmd), et
// attend que ready réponde sur son URI.
func startScratchMongo(ctx context.Context, bin, dbDir, sockDir string, ready func(context.Context, string) error) (*scratchMongo, error) {
	if bin == "" {
		bin = "mongod"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return nil, fmt.Errorf("base jetable : mongod introuvable (%s, --check-mongod) : %w", bin, err)
	}
	addr, err := deploy.FreeAddr()
	if err != nil {
		return nil, err
	}
	_, port, _ := net.SplitHostPort(addr)
	out := &safecmd.TailBuffer{Max: 4 << 10}
	cmd := safecmd.Command(context.Background(), path, "--dbpath", dbDir, "--port", port, "--bind_ip", "127.0.0.1",
		"--unixSocketPrefix", sockDir, "--quiet", "--wiredTigerCacheSizeGB", "0.25",
		"--setParameter", "diagnosticDataCollectionEnabled=false")
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("base jetable : %w", err)
	}
	m := &scratchMongo{
		URI:  "mongodb://" + url.PathEscape(filepath.Join(sockDir, "mongodb-"+port+".sock")),
		cmd:  cmd,
		done: make(chan struct{}),
	}
	var waitErr error
	go func() { waitErr = cmd.Wait(); close(m.done) }()
	deadline := time.Now().Add(scratchReadyTimeout)
	for {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := ready(rctx, m.URI)
		cancel()
		if err == nil {
			return m, nil
		}
		select {
		case <-m.done:
			return nil, fmt.Errorf("base jetable : mongod arrêté au démarrage (%v) : %s", waitErr, strings.TrimSpace(out.String()))
		default:
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			m.Stop()
			return nil, fmt.Errorf("base jetable : mongod ne répond pas : %w", err)
		}
		select {
		case <-m.done:
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Stop : SIGTERM au groupe, puis SIGKILL après 10 s.
func (m *scratchMongo) Stop() {
	select {
	case <-m.done:
		safecmd.Reap(m.cmd)
		return
	default:
	}
	syscall.Kill(-m.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-m.done:
	case <-time.After(10 * time.Second):
		safecmd.KillGroup(m.cmd)
		<-m.done
	}
	safecmd.Reap(m.cmd)
}

// serveSocketProxy relaie addr (TCP, hôte) vers le socket Unix sock, en
// gardant l'en-tête Host de la requête.
func serveSocketProxy(addr, sock string) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("relais du site de contrôle : %w", err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: "check"})
			r.Out.Host = r.In.Host
		},
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}},
		// Instance pas encore à l'écoute (ou arrêtée) : la connexion est
		// coupée, comme un port fermé — les sondes (deploy.Smoke) réessaient
		// sur une erreur de connexion, mais échouent sur une réponse non 200.
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			if hj, ok := w.(http.Hijacker); ok {
				if c, _, err := hj.Hijack(); err == nil {
					c.Close()
					return
				}
			}
			w.WriteHeader(http.StatusBadGateway)
		},
		// L'arrêt de l'instance coupe les réponses en cours : rien à
		// journaliser.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return func() { srv.Close() }, nil
}
