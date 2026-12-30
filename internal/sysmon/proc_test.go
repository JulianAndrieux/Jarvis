package sysmon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "proc", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestParseCPU(t *testing.T) {
	cpu, cores, err := ParseCPU(openFixture(t, "stat"))
	if err != nil {
		t.Fatal(err)
	}
	if cores != 8 {
		t.Errorf("cœurs = %d, veut 8", cores)
	}
	want := CPUTimes{User: 10000, Nice: 500, System: 3000, Idle: 80000, IOWait: 1000, SoftIRQ: 500}
	if cpu != want {
		t.Errorf("cpu = %+v, veut %+v", cpu, want)
	}
	if cpu.Total() != 95000 {
		t.Errorf("total = %d, veut 95000", cpu.Total())
	}
}

func TestParseCPU_Malformed(t *testing.T) {
	for _, in := range []string{"", "intr 1 2\n", "cpu  1 2\n", "cpu  a b c d e\n"} {
		if _, _, err := ParseCPU(strings.NewReader(in)); err == nil {
			t.Errorf("ParseCPU(%q) : erreur attendue", in)
		}
	}
}

func TestParseLoadAvg(t *testing.T) {
	got, err := ParseLoadAvg(openFixture(t, "loadavg"))
	if err != nil {
		t.Fatal(err)
	}
	if got != [3]float64{0.52, 0.78, 1.05} {
		t.Errorf("charge = %v", got)
	}
	for _, in := range []string{"", "0.5 x 1\n", "0.5\n"} {
		if _, err := ParseLoadAvg(strings.NewReader(in)); err == nil {
			t.Errorf("ParseLoadAvg(%q) : erreur attendue", in)
		}
	}
}

func TestParseMemInfo(t *testing.T) {
	m, err := ParseMemInfo(openFixture(t, "meminfo"))
	if err != nil {
		t.Fatal(err)
	}
	want := Memory{Total: 16303428 * 1024, Available: 9876544 * 1024, SwapTotal: 4194304 * 1024, SwapFree: 4094304 * 1024}
	if m != want {
		t.Errorf("mémoire = %+v, veut %+v", m, want)
	}
	if m.Used() != (16303428-9876544)*1024 {
		t.Errorf("utilisée = %d", m.Used())
	}
	if _, err := ParseMemInfo(strings.NewReader("")); err == nil {
		t.Error("meminfo vide : erreur attendue")
	}
	if _, err := ParseMemInfo(strings.NewReader("MemTotal: abc kB\n")); err == nil {
		t.Error("valeur illisible : erreur attendue")
	}
}

func TestParseDiskStats_WholeDisksOnly(t *testing.T) {
	got, err := ParseDiskStats(openFixture(t, "diskstats"))
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{"sda", "sdb", "nvme0n1"} {
		if _, ok := got[keep]; !ok {
			t.Errorf("%s absent", keep)
		}
	}
	for _, drop := range []string{"sda1", "loop0", "ram0", "nvme0n1p1"} {
		if _, ok := got[drop]; ok {
			t.Errorf("%s présent : seuls les disques entiers comptent", drop)
		}
	}
	if got["sda"] != (DiskCounters{ReadBytes: 20000 * 512, WriteBytes: 40000 * 512}) {
		t.Errorf("sda = %+v", got["sda"])
	}
	if _, err := ParseDiskStats(strings.NewReader("   8 0 sda 1 2\n")); err == nil {
		t.Error("ligne tronquée : erreur attendue")
	}
}

func TestParseNetDev(t *testing.T) {
	got, err := ParseNetDev(openFixture(t, "net_dev"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["lo"]; ok {
		t.Error("lo présent")
	}
	if got["eth0"] != (NetCounters{RxBytes: 1000000, TxBytes: 200000}) {
		t.Errorf("eth0 = %+v", got["eth0"])
	}
	// Nom collé au compteur (« eth0:1300000 ») : format réel du noyau.
	got, err = ParseNetDev(openFixture(t, "net_dev2"))
	if err != nil {
		t.Fatal(err)
	}
	if got["eth0"].RxBytes != 1300000 {
		t.Errorf("eth0 collé = %+v", got["eth0"])
	}
	if _, err := ParseNetDev(strings.NewReader("h\nh\n  eth0: 1 2\n")); err == nil {
		t.Error("ligne tronquée : erreur attendue")
	}
}
