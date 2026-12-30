package sysmon

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func rawFrom(t *testing.T, stat, disk, net string, at time.Time) Raw {
	t.Helper()
	cpu, cores, err := ParseCPU(openFixture(t, stat))
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDiskStats(openFixture(t, disk))
	if err != nil {
		t.Fatal(err)
	}
	n, err := ParseNetDev(openFixture(t, net))
	if err != nil {
		t.Fatal(err)
	}
	return Raw{At: at, CPU: cpu, Cores: cores, HasCPU: true, Disks: d, Nets: n}
}

func TestCompute(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	prev := rawFrom(t, "stat", "diskstats", "net_dev", t0)
	cur := rawFrom(t, "stat2", "diskstats2", "net_dev2", t0.Add(10*time.Second))
	cur.Load = [3]float64{1, 2, 3}
	cur.Errors = []string{"gpu : absent"}
	s := Compute(prev, cur)

	// Δtotal = 600+200+800+100+100 = 1800 ; Δ(idle+iowait) = 900.
	if math.Abs(s.CPUPercent-50) > 0.01 {
		t.Errorf("CPU = %.2f %%, veut 50", s.CPUPercent)
	}
	if s.Cores != 8 || s.Load != [3]float64{1, 2, 3} {
		t.Errorf("cœurs/charge : %+v", s)
	}
	// sda +2000 secteurs, sdb +4000 en lecture : 6000×512/10 s.
	if s.DiskReadBps != 6000*512/10.0 {
		t.Errorf("lecture = %v", s.DiskReadBps)
	}
	if s.DiskWriteBps != 4000*512/10.0 {
		t.Errorf("écriture = %v", s.DiskWriteBps)
	}
	// lo exclu : seule eth0 compte.
	if s.NetRxBps != 30000 || s.NetTxBps != 3000 {
		t.Errorf("réseau = %v / %v", s.NetRxBps, s.NetTxBps)
	}
	if len(s.Errors) != 1 {
		t.Errorf("erreurs non recopiées : %v", s.Errors)
	}
}

func TestCompute_CounterGoingBackwardsAndZeroDuration(t *testing.T) {
	t0 := time.Now()
	a := rawFrom(t, "stat2", "diskstats2", "net_dev2", t0)
	b := rawFrom(t, "stat", "diskstats", "net_dev", t0.Add(10*time.Second))
	s := Compute(a, b)
	if s.CPUPercent != 0 || s.DiskReadBps != 0 || s.NetRxBps != 0 {
		t.Errorf("compteurs qui reculent : %+v", s)
	}
	b.At = t0
	s = Compute(rawFrom(t, "stat", "diskstats", "net_dev", t0), rawFrom(t, "stat2", "diskstats2", "net_dev2", t0))
	if s.DiskReadBps != 0 || s.NetRxBps != 0 {
		t.Errorf("Δt nul : %+v", s)
	}
}

func TestProcSource_MissingFilesAreNotFatal(t *testing.T) {
	raw, err := ProcSource{Root: t.TempDir()}.Read(context.Background())
	if err != nil {
		t.Fatalf("erreur fatale : %v", err)
	}
	if len(raw.Errors) == 0 {
		t.Error("fichiers absents non signalés")
	}
	if raw.HasCPU {
		t.Error("CPU marqué lu sans /proc/stat")
	}
}

type fakeGPU struct {
	gpus []GPU
	err  error
}

func (f fakeGPU) Read(context.Context) ([]GPU, error) { return f.gpus, f.err }

func TestProcSource_ReadsTree(t *testing.T) {
	root := t.TempDir()
	copyTo := func(src, dst string) {
		b, err := os.ReadFile(filepath.Join("testdata", "proc", src))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, dst)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dst), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copyTo("stat", "stat")
	copyTo("loadavg", "loadavg")
	copyTo("meminfo", "meminfo")
	copyTo("diskstats", "diskstats")
	copyTo("net_dev", "net/dev")
	raw, err := ProcSource{Root: root, GPU: fakeGPU{gpus: []GPU{{Name: "RTX"}}}}.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Errors) != 0 {
		t.Errorf("erreurs : %v", raw.Errors)
	}
	if !raw.HasCPU || raw.Cores != 8 || raw.Memory.Total == 0 || raw.Load[0] != 0.52 || len(raw.GPUs) != 1 {
		t.Errorf("lecture incomplète : %+v", raw)
	}
	if raw.At.IsZero() {
		t.Error("heure absente")
	}
}
