package templates

import (
	"fmt"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/sysmon"
)

// MonitoringLiveView : la charge de la machine et la disponibilité de
// Jarvis (fragment rafraîchi toutes les 15 s).
type MonitoringLiveView struct {
	// Enabled : la supervision tourne (--monitor).
	Enabled bool
	// HasSample : au moins un échantillon (il en faut deux lectures).
	HasSample bool
	WSL       bool
	Sample    sysmon.Sample
	// Points des courbes (attribut points d'une polyline) sur l'heure
	// passée ; DiskMax/NetMax : l'échelle des débits.
	CPUPoints, MemPoints, DiskPoints, NetPoints string
	DiskMax, NetMax                             float64
	Span                                        time.Duration
	Avail                                       *sysmon.AvailabilityStats
}

// StorageServerView : un serveur MongoDB prêt à afficher.
type StorageServerView struct {
	sysmon.ServerSizes
	// Remaining : espace restant (disque du serveur, ou quota déclaré
	// d'Atlas) ; RemainingLabel : ce que ce chiffre représente.
	Remaining      int64
	RemainingKnown bool
	RemainingLabel string
	Capacity       int64
	UsedPercent    float64
	Class          string
}

// VolumeView : un volume et sa jauge.
type VolumeView struct {
	sysmon.VolumeUsage
	Percent float64
	Class   string
}

// MonitoringStorageView : bases, volumes et dossiers (fragment rafraîchi
// toutes les minutes).
type MonitoringStorageView struct {
	Servers     []StorageServerView
	Volumes     []VolumeView
	Dirs        []sysmon.DirSize
	DirsAt      time.Time
	DirsPending bool
	DirsOff     bool
}

// Sparkline : l'attribut points d'une polyline de largeur w et hauteur h ;
// max = 0 : échelle sur la plus grande valeur. Valeurs bornées au cadre.
func Sparkline(values []float64, max, w, h float64) string {
	if len(values) == 0 {
		return ""
	}
	if max <= 0 {
		for _, v := range values {
			if v > max {
				max = v
			}
		}
		if max <= 0 {
			max = 1
		}
	}
	if len(values) == 1 {
		values = []float64{values[0], values[0]}
	}
	var b strings.Builder
	for i, v := range values {
		x := float64(i) * w / float64(len(values)-1)
		y := h - v/max*h
		if y < 0 {
			y = 0
		}
		if y > h {
			y = h
		}
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
	}
	return b.String()
}

// Percent : used/total en %, borné à [0, 100] ; 0 si total est nul.
func Percent(used, total float64) float64 {
	if total <= 0 {
		return 0
	}
	p := 100 * used / total
	if p > 100 {
		return 100
	}
	if p < 0 {
		return 0
	}
	return p
}

// UsageClass : classe d'une jauge — warn au-delà de 85 %, bad au-delà de
// 95 %.
func UsageClass(p float64) string {
	switch {
	case p > 95:
		return "bad"
	case p > 85:
		return "warn"
	}
	return ""
}

// Rate : un débit lisible (« 1,2 Mo/s »).
func Rate(bps float64) string {
	if bps < 0 {
		bps = 0
	}
	return HumanSize(int64(bps)) + "/s"
}

// Duration : une durée lisible (« 3 j 4 h », « 12 min »).
func Duration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	days := int(d / (24 * time.Hour))
	hours := int(d % (24 * time.Hour) / time.Hour)
	mins := int(d % time.Hour / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%d j %d h", days, hours)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%d h %d min", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%d h", hours)
	case mins > 0:
		return fmt.Sprintf("%d min", mins)
	}
	return fmt.Sprintf("%d s", int(d/time.Second))
}

// pct1 / pct2 : un pourcentage à une ou deux décimales, virgule française.
func pct1(p float64) string { return strings.Replace(fmt.Sprintf("%.1f %%", p), ".", ",", 1) }
func pct2(p float64) string { return strings.Replace(fmt.Sprintf("%.2f %%", p), ".", ",", 1) }

// u64 : taille non signée vers HumanSize.
func u64(n uint64) string { return HumanSize(int64(n)) }

// gpuValue : une valeur de nvidia-smi, « — » si le pilote ne la donne pas.
func gpuValue(v float64, unit string) string {
	if v < 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%s", v, unit)
}

// barStyle : largeur d'une jauge.
func barStyle(p float64) string { return fmt.Sprintf("width: %.1f%%", p) }

// sysmonWindow : une fenêtre de disponibilité (alias pour le gabarit).
type sysmonWindow = sysmon.Window

// availClass : disponibilité sous 99 % à surveiller, sous 95 % mauvaise.
func availClass(p float64) string {
	switch {
	case p < 95:
		return "bad"
	case p < 99:
		return "warn"
	}
	return ""
}

func clock(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("02/01 15:04")
}
