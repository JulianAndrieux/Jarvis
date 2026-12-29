package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/cameras"
)

func newCamerasServer(t *testing.T) *Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/streams" {
			io.WriteString(w, `{"c510w_166":{"producers":[{"url":"rtsp://u:secret@h"}]}}`)
			return
		}
		io.WriteString(w, "video")
	}))
	t.Cleanup(up.Close)
	s := spacesServer(t)
	c, err := cameras.New(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.Cameras = c
	return s
}

func getFrom(s *Server, path, remote string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = remote
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, req)
	return rec
}

func TestCameras_Disabled(t *testing.T) {
	if rec := getFrom(spacesServer(t), "/cameras", "127.0.0.1:1"); rec.Code != http.StatusNotFound {
		t.Errorf("code %d, veut 404", rec.Code)
	}
}

func TestCameras_Page(t *testing.T) {
	rec := getFrom(newCamerasServer(t), "/cameras", "100.119.126.105:1")
	body := rec.Body.String()
	for _, want := range []string{`href="/cameras" class="active"`, `data-cam="c510w_166"`, "C510W (.166)"} {
		if !strings.Contains(body, want) {
			t.Errorf("%s absent", want)
		}
	}
	if strings.Contains(body, "secret") {
		t.Error("mot de passe dans la page")
	}
}

// Sans écran de connexion, seuls Tailscale et la machine elle-même voient
// les caméras : jamais le Wi-Fi de la maison, ni un relais.
func TestCameras_AccessWithoutAuth(t *testing.T) {
	s := newCamerasServer(t)
	for _, path := range []string{"/cameras", "/cameras/c510w_166/frame.mp4", "/cameras/c510w_166/hls/segment.ts"} {
		for remote, want := range map[string]int{
			"100.119.126.105:1": 200, "[fd7a:115c:a1e0::1]:1": 200, "127.0.0.1:1": 200, "[::ffff:100.64.0.1]:1": 200,
			"192.168.178.20:1": 403, "100.128.0.1:1": 403, "8.8.8.8:1": 403, "illisible": 403,
		} {
			if rec := getFrom(s, path, remote); rec.Code != want {
				t.Errorf("%s depuis %s : code %d, veut %d", path, remote, rec.Code, want)
			}
		}
		if rec := getFrom(s, path, "127.0.0.1:1", "X-Forwarded-For", "8.8.8.8"); rec.Code != 403 {
			t.Errorf("%s relayé : code %d, veut 403", path, rec.Code)
		}
	}
}

// Avec l'authentification, sans session : la connexion, pas la vidéo.
func TestCameras_AuthRequiresSession(t *testing.T) {
	s, _, _ := newAuthServer(t)
	s.Cameras = newCamerasServer(t).Cameras
	if rec := getFrom(s, "/cameras/c510w_166/frame.mp4", "127.0.0.1:1"); rec.Code == 200 {
		t.Error("vidéo servie sans session")
	}
}
