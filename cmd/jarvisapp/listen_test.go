package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

func TestListenHTTP_TCP(t *testing.T) {
	ln, err := listenHTTP(httpFlags{Addr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if n := ln.Addr().Network(); n != "tcp" {
		t.Errorf("réseau = %q", n)
	}
}

// Sécu relecture-visuelle-env-hote-code-non-rel : une instance de contrôle
// enfermée sans réseau écoute sur un socket Unix (--listen-socket) ; le
// relais de l'hôte y mène. Une connexion par ce socket est locale : elle
// passe le filtre Tailscale comme le bouclage.
func TestListenHTTP_Socket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "app.sock")
	ln, err := listenHTTP(httpFlags{Addr: "127.0.0.1:1", ListenSocket: sock})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if n := ln.Addr().Network(); n != "unix" {
		t.Errorf("réseau = %q", n)
	}
	if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket : %v %v", fi, err)
	}
	go http.Serve(ln, tailnetOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !ap.Addr().IsLoopback() {
			t.Errorf("RemoteAddr = %q", r.RemoteAddr)
		}
		io.WriteString(w, "ok")
	}), false))
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	resp, err := client.Get("http://check/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Errorf("réponse = %d %q", resp.StatusCode, body)
	}
}

func TestListenHTTP_SocketRefusesRelative(t *testing.T) {
	if ln, err := listenHTTP(httpFlags{ListenSocket: "app.sock"}); err == nil {
		ln.Close()
		t.Fatal("chemin relatif accepté")
	}
}
