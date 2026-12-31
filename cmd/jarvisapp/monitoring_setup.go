package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

// Câblage de la supervision (ticket « Page admin »).

// monitorServer : un serveur MongoDB à mesurer.
type monitorServer struct {
	Name, Role, URI string
	Cloud           bool
}

// monitorServerPlan : les serveurs à mesurer et leur rôle, d'après le
// choix de la base au démarrage (jalon 57).
func monitorServerPlan(localURI, atlasURI string, local, fallback bool) []monitorServer {
	var out []monitorServer
	switch {
	case localURI != "" && fallback:
		out = append(out, monitorServer{Name: "MongoDB local", Role: "injoignable au démarrage", URI: localURI})
		out = append(out, monitorServer{Name: "Atlas", Role: "repli (en service)", URI: atlasURI, Cloud: true})
	case localURI != "" && local:
		out = append(out, monitorServer{Name: "MongoDB local", Role: "en service", URI: localURI})
		if atlasURI != "" && atlasURI != localURI {
			out = append(out, monitorServer{Name: "Atlas", Role: "réplique", URI: atlasURI, Cloud: true})
		}
	default:
		if atlasURI != "" {
			out = append(out, monitorServer{Name: "Atlas", Role: "en service", URI: atlasURI, Cloud: true})
		}
	}
	return out
}

// monitorSizers ouvre un client par serveur (sans attendre : un serveur
// injoignable se verra sur la page, pas au démarrage).
func monitorSizers(plan []monitorServer, db string, logf func(string, ...any)) []sysmon.DBSizer {
	var out []sysmon.DBSizer
	for _, p := range plan {
		server := sysmon.DBServer{Name: p.Name, Role: p.Role, Cloud: p.Cloud}
		client, err := mongo.Connect(options.Client().ApplyURI(p.URI).SetServerSelectionTimeout(8 * time.Second))
		if err != nil {
			logf("jarvisapp: supervision de %s : %v", p.Name, err)
			out = append(out, sysmon.FakeSizer{Result: sysmon.ServerSizes{Server: server, Err: err.Error()}})
			continue
		}
		out = append(out, &sysmon.CachedSizer{Sizer: sysmon.MongoSizer{Server: server, Client: client, DB: db}})
	}
	return out
}

// monitorConfig : les options de la supervision.
type monitorConfig struct {
	Enabled          bool
	Interval         time.Duration
	AvailabilityFile string
	Home, ModuleDir  string
	WorkDir          string
	// NvidiaSMI : chemin de nvidia-smi ; vide = recherche, « none » = pas
	// de GPU supervisé.
	NvidiaSMI string
	// Go lance une boucle de fond (l'arrêt propre l'attend) ; nil = go fn(ctx).
	Go func(fn func(context.Context))
}

// monitorParts : ce que la supervision fournit au serveur web.
type monitorParts struct {
	SysMon       *sysmon.Sampler
	Availability *sysmon.Tracker
	DirSizes     *sysmon.DirSizer
	Volumes      []sysmon.Volume
	WSL          bool
}

// startMonitoring ouvre la session de disponibilité et lance
// l'échantillonneur et la mesure des dossiers. Rien de fatal : un journal
// de disponibilité illisible ou impossible à écrire passe en mémoire.
func startMonitoring(ctx context.Context, cfg monitorConfig, logf func(string, ...any)) monitorParts {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if !cfg.Enabled {
		return monitorParts{}
	}
	start := func(fn func(context.Context)) {
		if cfg.Go != nil {
			cfg.Go(fn)
			return
		}
		go fn(ctx)
	}
	var p monitorParts
	tracker := &sysmon.Tracker{Path: cfg.AvailabilityFile, Tick: time.Minute, Logf: logf}
	if err := tracker.Start(); err != nil {
		logf("jarvisapp: disponibilité : %v — suivie en mémoire seulement", err)
		tracker = &sysmon.Tracker{Tick: time.Minute, Logf: logf}
		_ = tracker.Start()
	}
	start(tracker.Run)
	p.Availability = tracker

	src := sysmon.ProcSource{}
	bin := cfg.NvidiaSMI
	if bin == "" {
		bin = sysmon.FindNvidiaSMI(exec.LookPath, func(path string) error { _, err := os.Stat(path); return err })
	}
	if bin != "" && bin != "none" {
		src.GPU = sysmon.NvidiaSMI{Bin: bin}
		logf("jarvisapp: supervision : GPU via %s", bin)
	} else {
		logf("jarvisapp: supervision : aucun nvidia-smi, GPU non supervisé")
	}
	p.SysMon = &sysmon.Sampler{Source: src, Interval: cfg.Interval, Keep: 240, Logf: logf}
	start(p.SysMon.Run)

	var roots []sysmon.DirRoot
	if cfg.Home != "" {
		roots = append(roots, sysmon.DirRoot{Label: "~/.jarvis", Path: filepath.Join(cfg.Home, ".jarvis"), Depth: 1})
	}
	if cfg.ModuleDir != "" {
		roots = append(roots, sysmon.DirRoot{Label: "Dépôt", Path: cfg.ModuleDir})
	}
	p.DirSizes = &sysmon.DirSizer{Roots: roots}
	start(p.DirSizes.Run)

	osrelease, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	p.WSL = sysmon.IsWSL(string(osrelease))
	p.Volumes = sysmon.DefaultVolumes(cfg.Home, cfg.ModuleDir, cfg.WorkDir, p.WSL, func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	})
	return p
}
