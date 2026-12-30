package sysmon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Raw : les compteurs bruts lus à un instant. Les débits demandent deux
// lectures (Compute).
type Raw struct {
	At     time.Time
	CPU    CPUTimes
	Cores  int
	HasCPU bool
	Load   [3]float64
	Memory Memory
	Disks  map[string]DiskCounters
	Nets   map[string]NetCounters
	GPUs   []GPU
	// Errors : ce qui n'a pas pu être lu (fichier absent, GPU injoignable) —
	// jamais fatal, affiché sur la page.
	Errors []string
}

// Sample : la charge de la machine sur l'intervalle entre deux lectures.
type Sample struct {
	At           time.Time
	CPUPercent   float64
	Cores        int
	Load         [3]float64
	Memory       Memory
	DiskReadBps  float64
	DiskWriteBps float64
	NetRxBps     float64
	NetTxBps     float64
	GPUs         []GPU
	Errors       []string
}

// delta : cur − prev, 0 si le compteur a reculé (redémarrage, débordement).
func delta(prev, cur uint64) uint64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}

// Compute calcule un échantillon à partir de deux lectures successives.
func Compute(prev, cur Raw) Sample {
	s := Sample{
		At: cur.At, Cores: cur.Cores, Load: cur.Load, Memory: cur.Memory,
		GPUs: append([]GPU(nil), cur.GPUs...), Errors: append([]string(nil), cur.Errors...),
	}
	if prev.HasCPU && cur.HasCPU {
		total := delta(prev.CPU.Total(), cur.CPU.Total())
		idle := delta(prev.CPU.idle(), cur.CPU.idle())
		if total > 0 && idle <= total && cur.CPU.Total() >= prev.CPU.Total() && cur.CPU.idle() >= prev.CPU.idle() {
			s.CPUPercent = 100 * (1 - float64(idle)/float64(total))
		}
	}
	secs := cur.At.Sub(prev.At).Seconds()
	if secs <= 0 {
		return s
	}
	var rd, wr, rx, tx uint64
	for name, c := range cur.Disks {
		if p, ok := prev.Disks[name]; ok {
			rd += delta(p.ReadBytes, c.ReadBytes)
			wr += delta(p.WriteBytes, c.WriteBytes)
		}
	}
	for name, c := range cur.Nets {
		if p, ok := prev.Nets[name]; ok {
			rx += delta(p.RxBytes, c.RxBytes)
			tx += delta(p.TxBytes, c.TxBytes)
		}
	}
	s.DiskReadBps = float64(rd) / secs
	s.DiskWriteBps = float64(wr) / secs
	s.NetRxBps = float64(rx) / secs
	s.NetTxBps = float64(tx) / secs
	return s
}

// Source : d'où viennent les compteurs bruts.
type Source interface {
	Read(ctx context.Context) (Raw, error)
}

// ProcSource lit /proc (Root, "/proc" par défaut) et, si GPU est défini,
// nvidia-smi. Un fichier absent (macOS, conteneur) est noté dans
// Raw.Errors, jamais fatal.
type ProcSource struct {
	Root string
	GPU  GPUReader
	Now  func() time.Time
}

// Read lit tous les compteurs.
func (p ProcSource) Read(ctx context.Context) (Raw, error) {
	root := p.Root
	if root == "" {
		root = "/proc"
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	raw := Raw{At: now()}
	read := func(name string, parse func(*os.File) error) {
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			raw.Errors = append(raw.Errors, fmt.Sprintf("%s : non mesuré sur cette plateforme", name))
			return
		}
		defer f.Close()
		if err := parse(f); err != nil {
			raw.Errors = append(raw.Errors, err.Error())
		}
	}
	read("stat", func(f *os.File) (err error) {
		raw.CPU, raw.Cores, err = ParseCPU(f)
		raw.HasCPU = err == nil
		return err
	})
	read("loadavg", func(f *os.File) (err error) { raw.Load, err = ParseLoadAvg(f); return err })
	read("meminfo", func(f *os.File) (err error) { raw.Memory, err = ParseMemInfo(f); return err })
	read("diskstats", func(f *os.File) (err error) { raw.Disks, err = ParseDiskStats(f); return err })
	read(filepath.Join("net", "dev"), func(f *os.File) (err error) { raw.Nets, err = ParseNetDev(f); return err })
	if p.GPU != nil {
		gpus, err := p.GPU.Read(ctx)
		if err != nil {
			raw.Errors = append(raw.Errors, err.Error())
		}
		raw.GPUs = gpus
	}
	return raw, nil
}
