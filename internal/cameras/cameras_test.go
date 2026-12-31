package cameras

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fakeGo2rtc(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	up := httptest.NewServer(h)
	t.Cleanup(up.Close)
	c, err := New(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNew_RejectsBadURL(t *testing.T) {
	for _, raw := range []string{"", "127.0.0.1:1984", "ftp://x", "http://"} {
		if _, err := New(raw); err == nil {
			t.Errorf("New(%q) accepté", raw)
		}
	}
}

// go2rtc renvoie les adresses RTSP complètes, mot de passe compris : seuls
// les noms doivent en sortir.
func TestList_NamesOnlySorted(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/streams" {
			t.Errorf("chemin %s", r.URL.Path)
		}
		io.WriteString(w, `{"c510w_166":{"producers":[{"url":"rtsp://u:secret@h/stream1"}]},"c210_30":{},"bad name":{}}`)
	})
	got, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Camera{{"c210_30", "C210 (.30)"}, {"c510w_166", "C510W (.166)"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("List = %+v, veut %+v", got, want)
	}
}

func TestList_UpstreamError(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	if _, err := c.List(context.Background()); err == nil {
		t.Error("erreur attendue")
	}
}

func TestServeMedia_Forwards(t *testing.T) {
	var gotPath, gotCookie string
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotCookie = r.URL.RequestURI(), r.Header.Get("Cookie")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		io.WriteString(w, "ok")
	})
	for _, tc := range []struct{ file, query, want string }{
		{"frame.mp4", "", "/api/frame.mp4?src=c1"},
		{"stream.mp4", "src=rtsp://ailleurs", "/api/stream.mp4?src=c1&video=h264"},
		{"stream.m3u8", "", "/api/stream.m3u8?src=c1&video=h264"},
		{"hls/playlist.m3u8", "id=aB3&x=1", "/api/hls/playlist.m3u8?id=aB3"},
		{"hls/segment.ts", "id=aB3&n=4", "/api/hls/segment.ts?id=aB3&n=4"},
		{"hls/segment.m4s", "id=aB3&n=4", "/api/hls/segment.m4s?id=aB3&n=4"},
		{"hls/init.mp4", "id=aB3", "/api/hls/init.mp4?id=aB3"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/x?"+tc.query, nil)
		req.Header.Set("Cookie", "session=1")
		c.ServeMedia(rec, req, "c1", tc.file)
		if rec.Code != 200 || gotPath != tc.want {
			t.Errorf("%s : code %d, amont %q, veut %q", tc.file, rec.Code, gotPath, tc.want)
		}
		if gotCookie != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s : cookie transmis ou CORS ouvert", tc.file)
		}
	}
}

func TestServeMedia_Refuses(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("amont appelé : %s", r.URL) })
	for _, tc := range [][2]string{{"c1", "config"}, {"c1", "../streams"}, {"rtsp://x", "stream.mp4"}, {"", "stream.mp4"}} {
		rec := httptest.NewRecorder()
		c.ServeMedia(rec, httptest.NewRequest("GET", "/x", nil), tc[0], tc[1])
		if rec.Code != 404 {
			t.Errorf("%v : code %d, veut 404", tc, rec.Code)
		}
	}
}

// Le message d'erreur de go2rtc peut citer l'adresse de la caméra.
func TestServeMedia_HidesUpstreamError(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rtsp://u:secret@h refusé", 500)
	})
	rec := httptest.NewRecorder()
	c.ServeMedia(rec, httptest.NewRequest("GET", "/x", nil), "c1", "frame.mp4")
	if rec.Code != 502 || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("code %d, corps %q", rec.Code, rec.Body.String())
	}
}

// Jarvis pose lui-même ses en-têtes de sécurité (audit SEC-02) ; ceux de
// go2rtc s'y ajouteraient (ReverseProxy recopie par Add).
func TestProxy_DropsUpstreamSecurityHeaders(t *testing.T) {
	c := fakeGo2rtc(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src *")
		w.Header().Set("Referrer-Policy", "unsafe-url")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		io.WriteString(w, "ok")
	})
	rec := httptest.NewRecorder()
	c.ServeMedia(rec, httptest.NewRequest("GET", "/x", nil), "c1", "frame.mp4")
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options"} {
		if v := rec.Header().Values(k); len(v) != 0 {
			t.Errorf("%s recopié de go2rtc : %q", k, v)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Error("en-têtes de Jarvis perdus")
	}
}
