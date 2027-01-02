package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// listenHTTP : l'écoute de l'application — --addr en TCP, ou le socket
// Unix de --listen-socket. Une instance de contrôle enfermée sans réseau
// (Sécu relecture-visuelle-env-hote-code-non-rel) écoute sur un socket du
// dossier de son site ; le relais de l'hôte (serveSocketProxy) y mène,
// --addr restant l'adresse annoncée (en-tête Host).
func listenHTTP(h httpFlags) (net.Listener, error) {
	if h.ListenSocket == "" {
		return net.Listen("tcp", h.Addr)
	}
	if !filepath.IsAbs(h.ListenSocket) {
		return nil, fmt.Errorf("--listen-socket : chemin absolu attendu, pas %q", h.ListenSocket)
	}
	ln, err := net.Listen("unix", h.ListenSocket)
	if err != nil {
		return nil, fmt.Errorf("--listen-socket : %w", err)
	}
	if err := os.Chmod(h.ListenSocket, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("--listen-socket : %w", err)
	}
	return loopbackListener{ln}, nil
}

// loopbackListener : une connexion par le socket Unix vient de la machine
// elle-même (dossier 0700, socket 0600) ; elle se présente comme le
// bouclage, que le filtre Tailscale (fromTailnet) admet.
type loopbackListener struct{ net.Listener }

func (l loopbackListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return loopbackConn{c}, nil
}

type loopbackConn struct{ net.Conn }

func (loopbackConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}
