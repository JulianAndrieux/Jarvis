package sysmon

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// CPUTimes : les compteurs cumulés de la ligne « cpu » de /proc/stat, en
// jiffies.
type CPUTimes struct {
	User, Nice, System, Idle, IOWait, IRQ, SoftIRQ, Steal uint64
}

// Total : tous les compteurs additionnés (guest est déjà compté dans user).
func (c CPUTimes) Total() uint64 {
	return c.User + c.Nice + c.System + c.Idle + c.IOWait + c.IRQ + c.SoftIRQ + c.Steal
}

// idle : temps où le processeur n'a rien calculé (attente disque comprise).
func (c CPUTimes) idle() uint64 { return c.Idle + c.IOWait }

// ParseCPU lit /proc/stat : la ligne agrégée « cpu » et le nombre de cœurs
// (lignes « cpuN »).
func ParseCPU(r io.Reader) (CPUTimes, int, error) {
	var (
		cpu   CPUTimes
		found bool
		cores int
	)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "cpu") {
			continue
		}
		if fields[0] != "cpu" {
			cores++
			continue
		}
		if len(fields) < 5 {
			return CPUTimes{}, 0, fmt.Errorf("/proc/stat : ligne cpu tronquée (%d champs)", len(fields))
		}
		vals := make([]uint64, 8)
		for i := 1; i < len(fields) && i <= 8; i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return CPUTimes{}, 0, fmt.Errorf("/proc/stat : champ %d illisible : %q", i, fields[i])
			}
			vals[i-1] = v
		}
		cpu = CPUTimes{vals[0], vals[1], vals[2], vals[3], vals[4], vals[5], vals[6], vals[7]}
		found = true
	}
	if err := sc.Err(); err != nil {
		return CPUTimes{}, 0, err
	}
	if !found {
		return CPUTimes{}, 0, errors.New("/proc/stat : pas de ligne cpu")
	}
	return cpu, cores, nil
}

// ParseLoadAvg lit /proc/loadavg : charge moyenne sur 1, 5 et 15 minutes.
func ParseLoadAvg(r io.Reader) ([3]float64, error) {
	var out [3]float64
	b, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil {
		return out, err
	}
	fields := strings.Fields(string(b))
	if len(fields) < 3 {
		return out, errors.New("/proc/loadavg : moins de trois valeurs")
	}
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			return out, fmt.Errorf("/proc/loadavg : %q illisible", fields[i])
		}
		out[i] = v
	}
	return out, nil
}

// Memory : mémoire et swap, en octets.
type Memory struct {
	Total, Available, SwapTotal, SwapFree uint64
}

// Used : mémoire réellement occupée (cache récupérable exclu).
func (m Memory) Used() uint64 {
	if m.Available > m.Total {
		return 0
	}
	return m.Total - m.Available
}

// SwapUsed : swap occupé.
func (m Memory) SwapUsed() uint64 {
	if m.SwapFree > m.SwapTotal {
		return 0
	}
	return m.SwapTotal - m.SwapFree
}

// ParseMemInfo lit /proc/meminfo (valeurs en kB, rendues en octets).
func ParseMemInfo(r io.Reader) (Memory, error) {
	var m Memory
	targets := map[string]*uint64{
		"MemTotal": &m.Total, "MemAvailable": &m.Available,
		"SwapTotal": &m.SwapTotal, "SwapFree": &m.SwapFree,
	}
	sc := bufio.NewScanner(r)
	seenTotal := false
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		dst, wanted := targets[name]
		if !wanted {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return Memory{}, fmt.Errorf("/proc/meminfo : %s sans valeur", name)
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return Memory{}, fmt.Errorf("/proc/meminfo : %s illisible : %q", name, fields[0])
		}
		*dst = v * 1024
		if name == "MemTotal" {
			seenTotal = true
		}
	}
	if err := sc.Err(); err != nil {
		return Memory{}, err
	}
	if !seenTotal {
		return Memory{}, errors.New("/proc/meminfo : pas de MemTotal")
	}
	return m, nil
}

// DiskCounters : octets lus et écrits depuis le démarrage.
type DiskCounters struct{ ReadBytes, WriteBytes uint64 }

// wholeDisk : un disque entier (pas une partition, ni un loop ou un ramdisk).
var wholeDisk = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|hd[a-z]+|nvme\d+n\d+)$`)

// ParseDiskStats lit /proc/diskstats, disques entiers seulement (compter
// aussi les partitions compterait deux fois chaque octet). Secteurs de
// 512 octets, quelle que soit la taille réelle du secteur (convention du
// noyau).
func ParseDiskStats(r io.Reader) (map[string]DiskCounters, error) {
	out := map[string]DiskCounters{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || !wholeDisk.MatchString(fields[2]) {
			continue
		}
		if len(fields) < 10 {
			return nil, fmt.Errorf("/proc/diskstats : ligne %s tronquée", fields[2])
		}
		read, err1 := strconv.ParseUint(fields[5], 10, 64)
		written, err2 := strconv.ParseUint(fields[9], 10, 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("/proc/diskstats : compteurs de %s illisibles", fields[2])
		}
		out[fields[2]] = DiskCounters{ReadBytes: read * 512, WriteBytes: written * 512}
	}
	return out, sc.Err()
}

// NetCounters : octets reçus et émis depuis le démarrage.
type NetCounters struct{ RxBytes, TxBytes uint64 }

// ParseNetDev lit /proc/net/dev, interface de boucle locale exclue.
func ParseNetDev(r io.Reader) (map[string]NetCounters, error) {
	out := map[string]NetCounters{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.Contains(name, "|") {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "lo" || name == "" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			return nil, fmt.Errorf("/proc/net/dev : ligne %s tronquée", name)
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("/proc/net/dev : compteurs de %s illisibles", name)
		}
		out[name] = NetCounters{RxBytes: rx, TxBytes: tx}
	}
	return out, sc.Err()
}
