package netwatch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Réponses réelles (Tailscale 1.106), réduites et anonymisées.
var answers = map[string]string{
	"status --json": `{"BackendState":"Running","MagicDNSSuffix":"x.ts.net","Health":[],
 "Self":{"ID":"n1","HostName":"PC","DNSName":"pc.x.ts.net.","OS":"windows","UserID":7,"TailscaleIPs":["100.64.0.1","fd7a::1"],"AllowedIPs":["100.64.0.1/32","fd7a::1/128","192.168.1.0/24"],"Online":true,"LastSeen":"0001-01-01T00:00:00Z"},
 "Peer":{"k2":{"ID":"n2","HostName":"localhost","DNSName":"iphone.x.ts.net.","OS":"iOS","UserID":7,"TailscaleIPs":["100.64.0.2"],"AllowedIPs":["100.64.0.2/32"],"KeyExpiry":"2027-06-25T20:37:18Z","Created":"2026-12-27T20:37:18Z"},
 "k3":{"ID":"n3","HostName":"autre","DNSName":"autre.y.ts.net.","UserID":9,"TailscaleIPs":["100.64.0.3"],"AllowedIPs":["100.64.0.3/32","0.0.0.0/0","::/0"]}}}`,
	"serve status --json": `{}`,
	"lock status --json":  `{"SchemaVersion":"1","Enabled":false}`,
	"get --json":          `{"auto-update":true,"ssh":false,"exit-node":"","shields-up":false}`,
}

func fakeCLI(change map[string]string) (CLI, *[]string) {
	var calls []string
	return CLI{Bin: "tailscale", run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		k := strings.Join(args, " ")
		calls = append(calls, k)
		if v, ok := change[k]; ok {
			if v == "" {
				return nil, errors.New("échec")
			}
			return []byte(v), nil
		}
		return []byte(answers[k]), nil
	}}, &calls
}

func TestCLI_Snapshot(t *testing.T) {
	c, _ := fakeCLI(nil)
	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Running || s.Lock || !s.AutoUp || len(s.Devices) != 3 {
		t.Fatalf("%+v", s)
	}
	pc, autre, tel := s.Devices[0], s.Devices[1], s.Devices[2]
	if !pc.Self || pc.Name != "pc" || !slices.Equal(pc.Routes, []string{"192.168.1.0/24"}) || !pc.KeyExpiry.IsZero() || pc.Foreign {
		t.Errorf("pc : %+v", pc)
	}
	if tel.Name != "iphone" || tel.KeyExpiry.IsZero() || tel.Created.IsZero() || tel.Foreign || len(tel.Routes) != 0 {
		t.Errorf("téléphone : %+v", tel)
	}
	if !autre.Foreign || !autre.ExitNode || len(autre.Routes) != 0 {
		t.Errorf("autre compte : %+v", autre)
	}
}

func TestCLI_Exposed(t *testing.T) {
	c, _ := fakeCLI(map[string]string{"serve status --json": `{"TCP":{"443":{"HTTPS":true},"2222":{"TCPForward":"127.0.0.1:22"}},"Web":{"pc.x.ts.net:443":{}},
 "Foreground":{"s":{"TCP":{"8443":{"HTTPS":true}},"Web":{"pc.x.ts.net:8443":{}},"AllowFunnel":{"pc.x.ts.net:8443":true}}}}`})
	s, err := c.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Funnel, []string{"pc.x.ts.net:8443"}) || !slices.Equal(s.Served, []string{"pc.x.ts.net:443", "port 2222"}) {
		t.Errorf("funnel %v, réseau %v", s.Funnel, s.Served)
	}
}

// Une donnée manquante n'est jamais prise pour « tout va bien ».
func TestCLI_PartialAnswerIsAnError(t *testing.T) {
	for k := range answers {
		for _, v := range []string{"", "pas du json"} {
			c, _ := fakeCLI(map[string]string{k: v})
			if _, err := c.Snapshot(context.Background()); err == nil {
				t.Errorf("%s = %q accepté", k, v)
			}
		}
		if k == "serve status --json" {
			continue // {} : rien de publié
		}
		c, _ := fakeCLI(map[string]string{k: "{}"})
		if _, err := c.Snapshot(context.Background()); err == nil {
			t.Errorf("%s vide accepté", k)
		}
	}
}

// Norme : Jarvis ne fait que lire Tailscale.
func TestCLI_OnlyReadOnlyCommands(t *testing.T) {
	c, calls := fakeCLI(nil)
	if _, err := c.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	slices.Sort(*calls)
	if want := []string{"get --json", "lock status --json", "serve status --json", "status --json"}; !slices.Equal(*calls, want) {
		t.Errorf("commandes %q", *calls)
	}
}
