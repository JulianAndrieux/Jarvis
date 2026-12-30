package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/JulianAndrieux/Jarvis/cmd/jarvisapp/templates"
	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

// Page Supervision de l'Admin (ticket « Page admin ») : charge de la
// machine et disponibilité (fragment rafraîchi toutes les 15 s), bases
// MongoDB, volumes et dossiers (fragment rafraîchi toutes les minutes).
// Lecture seule : trois GET, réservés au propriétaire comme tout /admin.

// monitorStorageTimeout : le délai commun des serveurs MongoDB interrogés
// (variable pour les tests).
var monitorStorageTimeout = 10 * time.Second

func (s *Server) monitoringRoutes(r chi.Router) {
	r.Get("/admin/monitoring", s.handleMonitoring)
	r.Get("/admin/monitoring/live", s.handleMonitoringLive)
	r.Get("/admin/monitoring/storage", s.handleMonitoringStorage)
}

func (s *Server) handleMonitoring(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.MonitoringPage().Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render supervision: %v\n", err)
	}
}

func (s *Server) handleMonitoringLive(w http.ResponseWriter, r *http.Request) {
	var (
		latest  sysmon.Sample
		ok      bool
		history []sysmon.Sample
		avail   *sysmon.AvailabilityStats
	)
	if s.SysMon != nil {
		latest, ok = s.SysMon.Latest()
		history = s.SysMon.History()
	}
	if s.Availability != nil {
		st := s.Availability.Stats()
		avail = &st
	}
	v := buildMonitoringLive(s.SysMon != nil, ok, latest, history, avail)
	v.WSL = s.WSL
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.MonitoringLive(v).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render supervision: %v\n", err)
	}
}

// buildMonitoringLive prépare le fragment de charge : courbes sur
// l'historique gardé en mémoire.
func buildMonitoringLive(enabled, hasSample bool, latest sysmon.Sample, history []sysmon.Sample, avail *sysmon.AvailabilityStats) templates.MonitoringLiveView {
	v := templates.MonitoringLiveView{Enabled: enabled, HasSample: hasSample, Sample: latest, Avail: avail}
	if len(history) == 0 {
		return v
	}
	cpu := make([]float64, len(history))
	mem := make([]float64, len(history))
	disk := make([]float64, len(history))
	net := make([]float64, len(history))
	for i, h := range history {
		cpu[i] = h.CPUPercent
		mem[i] = templates.Percent(float64(h.Memory.Used()), float64(h.Memory.Total))
		disk[i] = h.DiskReadBps + h.DiskWriteBps
		net[i] = h.NetRxBps + h.NetTxBps
		if disk[i] > v.DiskMax {
			v.DiskMax = disk[i]
		}
		if net[i] > v.NetMax {
			v.NetMax = net[i]
		}
	}
	v.CPUPoints = templates.Sparkline(cpu, 100, 200, 40)
	v.MemPoints = templates.Sparkline(mem, 100, 200, 40)
	v.DiskPoints = templates.Sparkline(disk, 0, 200, 40)
	v.NetPoints = templates.Sparkline(net, 0, 200, 40)
	v.Span = history[len(history)-1].At.Sub(history[0].At)
	return v
}

func (s *Server) handleMonitoringStorage(w http.ResponseWriter, r *http.Request) {
	servers := querySizers(r.Context(), s.DBSizers, monitorStorageTimeout)
	volumes := make([]sysmon.VolumeUsage, 0, len(s.Volumes))
	for _, vol := range s.Volumes {
		volumes = append(volumes, sysmon.Usage(vol))
	}
	var (
		dirs   []sysmon.DirSize
		dirsAt time.Time
	)
	if s.DirSizes != nil {
		dirs, dirsAt = s.DirSizes.Sizes()
	}
	v := buildMonitoringStorage(servers, s.AtlasQuota, volumes, dirs, dirsAt)
	v.DirsOff = s.DirSizes == nil
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.MonitoringStorage(v).Render(r.Context(), w); err != nil {
		fmt.Fprintf(os.Stderr, "jarvisapp: render supervision: %v\n", err)
	}
}

// querySizers interroge les serveurs en parallèle ; un serveur qui ne rend
// pas la main dans le délai est noté « délai dépassé » sans retenir la page.
func querySizers(ctx context.Context, sizers []sysmon.DBSizer, timeout time.Duration) []sysmon.ServerSizes {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type result struct {
		i int
		s sysmon.ServerSizes
	}
	ch := make(chan result, len(sizers))
	for i, sz := range sizers {
		go func(i int, sz sysmon.DBSizer) { ch <- result{i, sz.Sizes(ctx)} }(i, sz)
	}
	out := make([]sysmon.ServerSizes, len(sizers))
	done := make([]bool, len(sizers))
	for n := 0; n < len(sizers); n++ {
		select {
		case r := <-ch:
			out[r.i], done[r.i] = r.s, true
		case <-ctx.Done():
			n = len(sizers)
		}
	}
	for i := range out {
		if !done[i] {
			out[i] = sysmon.ServerSizes{Server: sysmon.DBServer{Name: fmt.Sprintf("Serveur %d", i+1)}, Err: fmt.Sprintf("délai dépassé (%s)", timeout)}
		}
	}
	return out
}

// atlasRemaining : quota déclaré − (données + index), jamais négatif ;
// inconnu sans quota ou sans statistiques.
func atlasRemaining(stats *sysmon.DBStats, quota int64) (int64, bool) {
	if stats == nil || quota <= 0 {
		return 0, false
	}
	r := quota - (stats.Data + stats.Index)
	if r < 0 {
		r = 0
	}
	return r, true
}

// buildMonitoringStorage prépare le fragment de stockage : espace restant
// de chaque serveur (disque du serveur, ou quota déclaré d'Atlas), jauges
// des volumes.
func buildMonitoringStorage(servers []sysmon.ServerSizes, quota int64, volumes []sysmon.VolumeUsage, dirs []sysmon.DirSize, dirsAt time.Time) templates.MonitoringStorageView {
	var v templates.MonitoringStorageView
	for _, srv := range servers {
		sv := templates.StorageServerView{ServerSizes: srv}
		switch {
		case srv.Server.Cloud:
			if r, ok := atlasRemaining(srv.Jarvis, quota); ok {
				sv.Remaining, sv.RemainingKnown, sv.Capacity = r, true, quota
				sv.RemainingLabel = "≈ quota déclaré − (données + index)"
			} else if quota <= 0 {
				sv.RemainingLabel = "quota inconnu (--atlas-quota-mb)"
			}
		case srv.Jarvis != nil && srv.Jarvis.FSTotal > 0:
			r := srv.Jarvis.FSTotal - srv.Jarvis.FSUsed
			if r < 0 {
				r = 0
			}
			sv.Remaining, sv.RemainingKnown, sv.Capacity = r, true, srv.Jarvis.FSTotal
			sv.RemainingLabel = "disque du serveur"
		}
		if sv.RemainingKnown {
			sv.UsedPercent = templates.Percent(float64(sv.Capacity-sv.Remaining), float64(sv.Capacity))
			sv.Class = templates.UsageClass(sv.UsedPercent)
		}
		v.Servers = append(v.Servers, sv)
	}
	for _, vol := range volumes {
		p := templates.Percent(float64(vol.Used), float64(vol.Total))
		v.Volumes = append(v.Volumes, templates.VolumeView{VolumeUsage: vol, Percent: p, Class: templates.UsageClass(p)})
	}
	v.Dirs, v.DirsAt = dirs, dirsAt
	v.DirsPending = dirsAt.IsZero()
	return v
}
