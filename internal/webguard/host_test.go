package webguard

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func testHosts() Hosts {
	return NewHosts(
		[]string{"jarvis.tail1234.ts.net", "monpc"},
		[]netip.Addr{netip.MustParseAddr("100.101.102.103"), netip.MustParseAddr("172.20.1.2")},
		[]netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")},
	)
}

func TestHosts_Allowed(t *testing.T) {
	h := testHosts()
	accepted := []string{
		"127.0.0.1:8090", "127.0.0.1", "127.5.6.7:1",
		"localhost:8090", "LOCALHOST:8090", "localhost.:8090", "[::1]:8090", "[::1]",
		"jarvis.tail1234.ts.net", "JARVIS.tail1234.ts.net:443", "monpc:8090",
		"100.101.102.103:8090", "100.64.0.9:8090", "[fd7a:115c:a1e0::5]:8090", "172.20.1.2:8090",
	}
	for _, host := range accepted {
		if !h.Allowed(host) {
			t.Errorf("Allowed(%q) = false, veut true", host)
		}
	}
	refused := []string{
		"", "evil.example", "evil.example:8090",
		"localhost.evil.example", "127.0.0.1.nip.io:8090", "jarvis.tail1234.ts.net.evil.example", "sub.localhost",
		"8.8.8.8:8090", "[fe80::1%eth0]:8090", "monpc.evil",
		"a b", "a/b", ":8090", "[::1",
	}
	for _, host := range refused {
		if h.Allowed(host) {
			t.Errorf("Allowed(%q) = true, veut false (hôte inconnu)", host)
		}
	}
}

func TestHosts_Middleware(t *testing.T) {
	h := testHosts()
	var logged []string
	h.Logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	mw := h.Middleware(next)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		called, logged = false, nil
		req := httptest.NewRequest(method, "http://evil.example:8090/documents", nil)
		rec := httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if rec.Code != http.StatusMisdirectedRequest {
			t.Errorf("%s hôte inconnu : code %d, veut 421", method, rec.Code)
		}
		if called {
			t.Errorf("%s hôte inconnu : le handler suivant a été appelé", method)
		}
		if !strings.Contains(rec.Body.String(), "--allowed-hosts") {
			t.Errorf("le message doit dire quoi faire : %q", rec.Body.String())
		}
		if len(logged) != 1 || !strings.Contains(logged[0], "evil.example") || !strings.Contains(logged[0], "/documents") {
			t.Errorf("journal = %q, veut l'hôte et le chemin", logged)
		}

		called = false
		req = httptest.NewRequest(method, "http://127.0.0.1:8090/documents", nil)
		rec = httptest.NewRecorder()
		mw.ServeHTTP(rec, req)
		if !called {
			t.Errorf("%s hôte accepté : handler non appelé (code %d)", method, rec.Code)
		}
	}

	called = false
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	req.Host = ""
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, req)
	if rec.Code != http.StatusMisdirectedRequest || called {
		t.Errorf("Host vide : code %d (appelé %v), veut 421", rec.Code, called)
	}
}

func TestNewHosts_NormalisesNames(t *testing.T) {
	h := NewHosts([]string{" MonPC. ", "autre:8090", "", "[::1]"}, nil, nil)
	for _, host := range []string{"monpc", "MONPC:1", "autre", "autre:9999"} {
		if !h.Allowed(host) {
			t.Errorf("Allowed(%q) = false", host)
		}
	}
	got := strings.Join(h.Names(), ",")
	if got != "autre,monpc" {
		t.Errorf("Names() = %q, veut autre,monpc", got)
	}
}
