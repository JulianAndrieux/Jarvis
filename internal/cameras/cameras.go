// Package cameras relaie les flux des caméras de la maison, servis en local
// par go2rtc. L'API de go2rtc n'est jamais exposée telle quelle : elle donne
// les adresses RTSP avec leur mot de passe. Seuls les noms des caméras et une
// liste fermée de fichiers vidéo en sortent.
package cameras

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/httplimit"
)

// Camera : une caméra déclarée dans go2rtc.
type Camera struct{ Name, Label string }

// Client parle à go2rtc.
type Client struct {
	base *url.URL
	// maxBody borne la liste lue (0 : httplimit.MaxResponse) — audit SEC-14.
	maxBody int64
}

const listTimeout = 5 * time.Second

var (
	nameRe  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	tokenRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// media : fichiers relayés ; vrai si la caméra est désignée par src, faux
// pour la suite d'une session HLS, désignée par id.
var media = map[string]bool{
	"frame.mp4":         true,
	"stream.mp4":        true,
	"stream.m3u8":       true,
	"hls/playlist.m3u8": false,
	"hls/segment.ts":    false,
	"hls/init.mp4":      false,
	"hls/segment.m4s":   false,
}

// New : raw est l'adresse de go2rtc, par exemple http://127.0.0.1:1984.
func New(raw string) (*Client, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("cameras: adresse de go2rtc : %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("cameras: adresse de go2rtc invalide : %q", raw)
	}
	return &Client{base: &url.URL{Scheme: u.Scheme, Host: u.Host}}, nil
}

// List : les caméras déclarées, par nom.
func (c *Client) List(ctx context.Context) ([]Camera, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.String()+"/api/streams", nil)
	if err != nil {
		return nil, fmt.Errorf("cameras: %w", err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cameras: go2rtc injoignable : %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cameras: go2rtc répond %d", res.StatusCode)
	}
	var streams map[string]struct{}
	raw, err := httplimit.ReadAll(res.Body, c.maxBody)
	if err != nil {
		return nil, fmt.Errorf("cameras: réponse de go2rtc : %w", err)
	}
	if err := json.Unmarshal(raw, &streams); err != nil {
		return nil, fmt.Errorf("cameras: réponse de go2rtc illisible : %w", err)
	}
	var out []Camera
	for name := range streams {
		if nameRe.MatchString(name) {
			out = append(out, Camera{Name: name, Label: label(name)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// label : c210_30 (modèle, fin de l'adresse) devient « C210 (.30) ».
func label(name string) string {
	model, addr, ok := strings.Cut(name, "_")
	if !ok {
		return name
	}
	return strings.ToUpper(model) + " (." + addr + ")"
}

// ServeMedia relaie un fichier vidéo d'une caméra. Image seule, sans le son.
func (c *Client) ServeMedia(w http.ResponseWriter, r *http.Request, name, file string) {
	bySrc, ok := media[file]
	if !ok || !nameRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	// La requête amont est reconstruite : go2rtc accepte n'importe quelle
	// adresse dans src, rien du client n'y passe donc sans contrôle.
	q := url.Values{}
	if bySrc {
		q.Set("src", name)
		if file != "frame.mp4" {
			q.Set("video", "h264")
		}
	} else {
		for _, k := range []string{"id", "n"} {
			if v := r.URL.Query().Get(k); tokenRe.MatchString(v) {
				q.Set(k, v)
			}
		}
	}
	target := *c.base
	target.Path = "/api/" + file
	target.RawQuery = q.Encode()
	(&httputil.ReverseProxy{
		FlushInterval: -1, // vidéo en direct : ne rien retenir
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &target
			pr.Out.Host = target.Host
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Origin")
		},
		ModifyResponse: func(res *http.Response) error {
			if res.StatusCode >= 400 {
				res.Body.Close()
				return fmt.Errorf("go2rtc répond %d", res.StatusCode)
			}
			res.Header.Del("Access-Control-Allow-Origin")
			// Les en-têtes de sécurité sont posés par Jarvis (audit
			// SEC-02) : ReverseProxy ajouterait ceux de go2rtc aux siens.
			for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options"} {
				res.Header.Del(k)
			}
			res.Header.Set("Cache-Control", "no-store")
			res.Header.Set("Cross-Origin-Resource-Policy", "same-origin")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "Caméra indisponible.", http.StatusBadGateway)
		},
	}).ServeHTTP(w, r)
}
