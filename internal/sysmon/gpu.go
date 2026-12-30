package sysmon

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GPU : un processeur graphique NVIDIA. -1 = valeur non fournie par le
// pilote (« [N/A] »).
type GPU struct {
	Name        string
	Util        float64 // %
	MemUsedMiB  float64
	MemTotalMiB float64
	TempC       float64
}

// GPUReader : lit l'état des GPU.
type GPUReader interface {
	Read(ctx context.Context) ([]GPU, error)
}

// nvidiaQuery : les colonnes demandées à nvidia-smi, dans l'ordre lu par
// ParseNvidiaSMI.
const nvidiaQuery = "name,utilization.gpu,memory.used,memory.total,temperature.gpu"

// WSLNvidiaSMI : où le pilote Windows expose nvidia-smi dans WSL2 (hors du
// PATH par défaut).
const WSLNvidiaSMI = "/usr/lib/wsl/lib/nvidia-smi"

// ParseNvidiaSMI lit la sortie CSV (sans en-tête ni unités) de
// nvidia-smi --query-gpu.
func ParseNvidiaSMI(out string) ([]GPU, error) {
	var gpus []GPU
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		cols := strings.Split(line, ",")
		if len(cols) != 5 {
			return nil, fmt.Errorf("nvidia-smi : %d colonnes au lieu de 5 : %q", len(cols), line)
		}
		g := GPU{Name: strings.TrimSpace(cols[0])}
		dst := []*float64{&g.Util, &g.MemUsedMiB, &g.MemTotalMiB, &g.TempC}
		for i, p := range dst {
			v := strings.TrimSpace(cols[i+1])
			if v == "[N/A]" || v == "N/A" || strings.HasPrefix(v, "[Not Supported") {
				*p = -1
				continue
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return nil, fmt.Errorf("nvidia-smi : valeur illisible %q", v)
			}
			*p = f
		}
		gpus = append(gpus, g)
	}
	return gpus, nil
}

// NvidiaSMI interroge nvidia-smi, borné par Timeout (5 s par défaut) : un
// pilote bloqué ne doit pas bloquer l'échantillonneur.
type NvidiaSMI struct {
	Bin     string
	Timeout time.Duration
}

// Read lance nvidia-smi et lit sa sortie.
func (n NvidiaSMI) Read(ctx context.Context) ([]GPU, error) {
	timeout := n.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.Bin, "--query-gpu="+nvidiaQuery, "--format=csv,noheader,nounits")
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("nvidia-smi : délai de %s dépassé", timeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("nvidia-smi : %v %s", err, msg)
	}
	return ParseNvidiaSMI(stdout.String())
}

// FindNvidiaSMI : nvidia-smi dans le PATH, sinon l'emplacement de WSL2,
// sinon "" (pas de GPU NVIDIA à superviser).
func FindNvidiaSMI(lookPath func(string) (string, error), stat func(string) error) string {
	if p, err := lookPath("nvidia-smi"); err == nil && p != "" {
		return p
	}
	if stat(WSLNvidiaSMI) == nil {
		return WSLNvidiaSMI
	}
	return ""
}
