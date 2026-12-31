package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Audit SEC-01 : liste des hôtes acceptés et câblage du contrôle avant
// tous les autres.

func fixedHostname(name string) func() (string, error) {
	return func() (string, error) { return name, nil }
}

func ifaceAddrs(ips ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, ip := range ips {
			out = append(out, &net.IPNet{IP: net.ParseIP(ip), Mask: net.CIDRMask(24, 32)})
		}
		return out, nil
	}
}

func TestHostAllowList(t *testing.T) {
	hosts, err := hostAllowList(hostConfig{
		AllowedHosts:   "monpc.local, Autre:8090",
		Addr:           "0.0.0.0:8090",
		Public:         mustPublic(t),
		Hostname:       fixedHostname("DESKTOP-AB.home"),
		InterfaceAddrs: ifaceAddrs("100.101.102.103"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"monpc.local", "autre", "jarvis.tail1234.ts.net", "desktop-ab", "desktop-ab.home", "100.101.102.103:8090", "100.70.0.1", "127.0.0.1:8090", "localhost:8090"} {
		if !hosts.Allowed(host) {
			t.Errorf("%q refusé, veut accepté", host)
		}
	}
	for _, host := range []string{"evil.example", "0.0.0.0", "8.8.8.8"} {
		if hosts.Allowed(host) {
			t.Errorf("%q accepté, veut refusé", host)
		}
	}
}

func TestHostAllowList_RejectsBadEntries(t *testing.T) {
	for _, bad := range []string{"http://x", "x/y", "*.example", "a b"} {
		_, err := hostAllowList(hostConfig{AllowedHosts: bad, Addr: "127.0.0.1:8090"})
		if err == nil {
			t.Errorf("--allowed-hosts %q accepté, veut une erreur", bad)
		}
	}
}

func TestHostAllowList_ToleratesFailures(t *testing.T) {
	var logged int
	hosts, err := hostAllowList(hostConfig{
		Addr:           "jarvis.lan:8090",
		Hostname:       func() (string, error) { return "", errors.New("panne") },
		InterfaceAddrs: func() ([]net.Addr, error) { return nil, errors.New("panne") },
		Logf:           func(string, ...any) { logged++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hosts.Allowed("jarvis.lan:8090") || !hosts.Allowed("127.0.0.1:8090") {
		t.Error("l'hôte de --addr et le bouclage doivent rester acceptés")
	}
	if logged == 0 {
		t.Error("les pannes doivent être journalisées")
	}

	hosts, err = hostAllowList(hostConfig{Addr: "192.168.1.5:8090"})
	if err != nil {
		t.Fatal(err)
	}
	if !hosts.Allowed("192.168.1.5:8090") {
		t.Error("l'IP de --addr doit être acceptée")
	}
}

func TestFrontHandler_HostCheckedBeforeTailnet(t *testing.T) {
	s, _ := newTestServer(t, &blockingRunner{})
	mux := s.Routes()
	hosts, err := hostAllowList(hostConfig{Addr: "127.0.0.1:8090"})
	if err != nil {
		t.Fatal(err)
	}
	do := func(h http.Handler, host, remote string) int {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/health", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	h := s.frontHandler(mux, hosts, true)
	if got := do(h, "evil.example", "8.8.8.8:1"); got != http.StatusMisdirectedRequest {
		t.Errorf("hôte inconnu hors Tailscale : %d, veut 421 (l'hôte d'abord)", got)
	}
	if got := do(h, "127.0.0.1:8090", "8.8.8.8:1"); got != http.StatusForbidden {
		t.Errorf("hôte connu hors Tailscale : %d, veut 403", got)
	}
	if got := do(h, "127.0.0.1:8090", "127.0.0.1:1"); got != http.StatusOK {
		t.Errorf("hôte connu en local : %d, veut 200", got)
	}
	if got := do(s.frontHandler(mux, hosts, false), "evil.example", "127.0.0.1:1"); got != http.StatusMisdirectedRequest {
		t.Errorf("sans filtre Tailscale : %d, veut 421", got)
	}

	// Avec l'authentification : le contrôle ne dépend pas d'elle.
	as, _, _ := newAuthServer(t)
	if got := do(as.frontHandler(as.Routes(), hosts, true), "evil.example", "127.0.0.1:1"); got != http.StatusMisdirectedRequest {
		t.Errorf("avec authentification : %d, veut 421", got)
	}
}
