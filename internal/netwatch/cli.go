package netwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/safecmd"
)

// readOnlyCommands : les seules commandes de Tailscale que Jarvis lance.
var readOnlyCommands = struct{ Status, Serve, Lock, Prefs []string }{
	Status: []string{"status", "--json"},
	Serve:  []string{"serve", "status", "--json"},
	Lock:   []string{"lock", "status", "--json"},
	Prefs:  []string{"get", "--json"},
}

// maxOutput : au-delà, une réponse est refusée.
const maxOutput = 8 << 20

// CLI interroge le client Tailscale de la machine.
type CLI struct {
	Bin string
	// run : remplacé dans les tests.
	run func(ctx context.Context, bin string, args ...string) ([]byte, error)
}

// FindBin : le client Tailscale de la machine ("" : introuvable) — Linux,
// Windows vu depuis WSL, ou macOS.
func FindBin() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	for _, p := range []string{"/mnt/c/Program Files/Tailscale/tailscale.exe", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func runCLI(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cmd := safecmd.Command(ctx, bin, args...)
	out, errOut := &safecmd.TailBuffer{Max: maxOutput}, &safecmd.TailBuffer{}
	cmd.Stdout, cmd.Stderr = out, errOut
	err := cmd.Run()
	safecmd.Reap(cmd)
	if err != nil {
		return nil, fmt.Errorf("%w : %s", err, strings.TrimSpace(errOut.String()))
	}
	if out.Truncated() {
		return nil, fmt.Errorf("réponse trop longue")
	}
	return []byte(out.String()), nil
}

func (c CLI) query(ctx context.Context, into any, args []string) error {
	if c.Bin == "" {
		return fmt.Errorf("netwatch: client Tailscale introuvable (--tailscale-bin)")
	}
	run := c.run
	if run == nil {
		run = runCLI
	}
	data, err := run(ctx, c.Bin, args...)
	if err != nil {
		return fmt.Errorf("netwatch: tailscale %s : %w", strings.Join(args, " "), err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("netwatch: tailscale %s : réponse illisible : %w", strings.Join(args, " "), err)
	}
	return nil
}

type statusPeer struct {
	ID             string
	HostName       string
	DNSName        string
	OS             string
	UserID         int64
	TailscaleIPs   []string
	AllowedIPs     []string
	Tags           []string
	Online         bool
	LastSeen       time.Time
	Created        time.Time
	KeyExpiry      *time.Time
	Expired        bool
	ExitNode       bool
	ExitNodeOption bool
	ShareeNode     bool
}

type statusJSON struct {
	BackendState   string
	Self           *statusPeer
	Peer           map[string]*statusPeer
	Health         []string
	MagicDNSSuffix string
}

type serveConfig struct {
	TCP         map[string]json.RawMessage
	Web         map[string]json.RawMessage
	AllowFunnel map[string]bool
	Foreground  map[string]*serveConfig
}

// Snapshot lit l'état complet ; une seule lecture manquée est une erreur.
func (c CLI) Snapshot(ctx context.Context) (Snapshot, error) {
	var st statusJSON
	if err := c.query(ctx, &st, readOnlyCommands.Status); err != nil {
		return Snapshot{}, err
	}
	if st.BackendState == "" {
		return Snapshot{}, fmt.Errorf("netwatch: état de Tailscale sans BackendState")
	}
	s := Snapshot{Running: st.BackendState == "Running", State: st.BackendState, Network: st.MagicDNSSuffix, Health: st.Health}
	if s.Running && st.Self == nil {
		return Snapshot{}, fmt.Errorf("netwatch: état de Tailscale sans cet appareil")
	}
	var serve serveConfig
	if err := c.query(ctx, &serve, readOnlyCommands.Serve); err != nil {
		return Snapshot{}, err
	}
	s.Funnel, s.Served = exposed(serve)
	var lock struct{ Enabled *bool }
	if err := c.query(ctx, &lock, readOnlyCommands.Lock); err != nil {
		return Snapshot{}, err
	}
	var prefs struct {
		AutoUpdate *bool  `json:"auto-update"`
		SSH        *bool  `json:"ssh"`
		ExitNode   string `json:"exit-node"`
	}
	if err := c.query(ctx, &prefs, readOnlyCommands.Prefs); err != nil {
		return Snapshot{}, err
	}
	if lock.Enabled == nil || prefs.AutoUpdate == nil || prefs.SSH == nil {
		return Snapshot{}, fmt.Errorf("netwatch: réponse de Tailscale incomplète (version non prise en charge ?)")
	}
	s.Lock, s.AutoUp, s.SSH, s.ExitNode = *lock.Enabled, *prefs.AutoUpdate, *prefs.SSH, prefs.ExitNode
	if st.Self != nil {
		for _, p := range st.Peer {
			if p != nil {
				s.Devices = append(s.Devices, p.device(st.Self.UserID))
			}
		}
		slices.SortFunc(s.Devices, func(a, b Device) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
		self := st.Self.device(st.Self.UserID)
		self.Self = true
		s.Devices = append([]Device{self}, s.Devices...)
	}
	return s, nil
}

func (p *statusPeer) device(owner int64) Device {
	d := Device{ID: p.ID, OS: p.OS, Online: p.Online, LastSeen: p.LastSeen, Created: p.Created, Expired: p.Expired,
		ExitNode: p.ExitNodeOption, Tagged: len(p.Tags) > 0}
	// Le nom du réseau (« iphone-15-pro ») : un iPhone s'annonce « localhost ».
	d.Name, _, _ = strings.Cut(p.DNSName, ".")
	d.Name = cmp.Or(d.Name, p.HostName, p.ID)
	if p.KeyExpiry != nil {
		d.KeyExpiry = *p.KeyExpiry
	}
	d.Foreign = p.ShareeNode || (!d.Tagged && p.UserID != owner)
	if len(p.TailscaleIPs) > 0 {
		d.Address = p.TailscaleIPs[0]
	}
	// AllowedIPs : ses propres adresses, plus les réseaux acceptés.
	for _, a := range p.AllowedIPs {
		pre, err := netip.ParsePrefix(a)
		switch {
		case err != nil || slices.Contains(p.TailscaleIPs, pre.Addr().String()):
		case pre.Bits() == 0: // tout Internet : point de sortie
			d.ExitNode = true
		default:
			d.Routes = append(d.Routes, a)
		}
	}
	return d
}

// exposed : ce que « serve » publie, sur Internet (Funnel) ou dans le réseau.
func exposed(c serveConfig) (funnel, served []string) {
	for host, on := range c.AllowFunnel {
		if on {
			funnel = append(funnel, host)
		}
	}
	for host := range c.Web {
		if !c.AllowFunnel[host] {
			served = append(served, host)
		}
	}
	for port, raw := range c.TCP {
		var h struct{ HTTP, HTTPS bool }
		if json.Unmarshal(raw, &h) == nil && (h.HTTP || h.HTTPS) {
			continue // déjà dans Web
		}
		if !slices.ContainsFunc(funnel, func(f string) bool { return strings.HasSuffix(f, ":"+port) }) {
			served = append(served, "port "+port)
		}
	}
	for _, fg := range c.Foreground {
		if fg != nil {
			f, s := exposed(*fg)
			funnel, served = append(funnel, f...), append(served, s...)
		}
	}
	slices.Sort(funnel)
	slices.Sort(served)
	return slices.Compact(funnel), slices.Compact(served)
}
