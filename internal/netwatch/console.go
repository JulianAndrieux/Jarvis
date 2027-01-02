package netwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/httplimit"
)

// Console : ce que la console Tailscale sait et que le client local ignore.
type Console struct {
	At       time.Time // lecture
	OpenAll  bool      // les règles laissent tout appareil joindre tous les autres
	Approval bool      // un nouvel appareil attend une approbation
	Waiting  []Waiting // appareils en attente d'approbation, ou bloqués
	Outdated []string  // appareils à mettre à jour
	Pending  []Pending // routes demandées, pas acceptées
	Events   []Event   // du plus récent au plus ancien
}

// Waiting : un appareil qui n'a pas le droit d'entrer.
type Waiting struct{ ID, Name string }

func (c *Console) waits(id string) bool {
	return slices.ContainsFunc(c.Waiting, func(w Waiting) bool { return w.ID == id })
}

// Pending : un appareil demande à donner accès à un réseau, ou à servir de
// point de sortie, sans avoir été accepté.
type Pending struct {
	Device string
	Route  string // vide : point de sortie
}

// Event : un changement fait dans la console.
type Event struct {
	ID        string
	At        time.Time
	Who       string
	What      string
	Sensitive bool // signalé par une notification
}

// eventWindow : la période du journal relue et affichée.
const eventWindow = 14 * 24 * time.Hour

// Credentials : le client OAuth Tailscale de Jarvis, en lecture seule.
type Credentials struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// LoadCredentials lit le fichier ; ok=false s'il n'existe pas.
func LoadCredentials(path string) (c Credentials, ok bool, err error) {
	if path == "" {
		return c, false, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, false, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err == nil && (c.ClientID == "" || c.ClientSecret == "") {
		err = errors.New("client_id et client_secret sont requis")
	}
	if err != nil {
		return Credentials{}, false, fmt.Errorf("netwatch: %s : %w", path, err)
	}
	return c, true, nil
}

// ErrTooPowerful : la clé permet de modifier le réseau ; Jarvis ne s'en
// sert pas.
var ErrTooPowerful = errors.New("la clé Tailscale a des droits d'écriture : Jarvis la refuse, recrée-la en lecture seule")

// API lit la console Tailscale. Hors du jeton, aucune requête autre que GET
// (norme TestAPI_OnlyReads).
type API struct {
	Credentials Credentials
	Base        string // vide : https://api.tailscale.com
	Client      *http.Client
	Now         func() time.Time
	// allow vérifie les droits de la clé (nil : lecture seule exigée).
	allow func(scopes []string) error

	mu      sync.Mutex
	token   string
	expires time.Time
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *API) do(req *http.Request, into any) error {
	c := a.Client
	if c == nil {
		// Jamais de redirection : le jeton ne part que chez Tailscale.
		c = &http.Client{Timeout: 75 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	req.Header.Set("Accept", "application/json")
	what := req.Method + " " + req.URL.Path
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("netwatch: console Tailscale : %w", err)
	}
	defer resp.Body.Close()
	body, err := httplimit.ReadAll(resp.Body, 16<<20)
	if err != nil {
		return fmt.Errorf("netwatch: console Tailscale : %s : %w", what, err)
	}
	if resp.StatusCode != http.StatusOK {
		// Le corps n'est pas recopié : il pourrait citer la clé.
		return fmt.Errorf("netwatch: console Tailscale : %s : code %d", what, resp.StatusCode)
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(body, into); err != nil {
		return fmt.Errorf("netwatch: console Tailscale : %s : réponse illisible : %w", what, err)
	}
	return nil
}

func (a *API) base() string { return cmp.Or(a.Base, "https://api.tailscale.com") + "/api/v2" }

// auth rend un jeton valide ; une clé qui peut écrire est refusée.
func (a *API) auth(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && a.now().Before(a.expires) {
		return a.token, nil
	}
	form := url.Values{"client_id": {a.Credentials.ClientID}, "client_secret": {a.Credentials.ClientSecret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base()+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t struct {
		Token   string `json:"access_token"`
		Expires int    `json:"expires_in"`
		Scope   string `json:"scope"`
	}
	if err := a.do(req, &t); err != nil {
		return "", err
	}
	allow := a.allow
	if allow == nil {
		allow = readOnlyScopes
	}
	if err := allow(strings.Fields(t.Scope)); err != nil {
		return "", fmt.Errorf("netwatch: %w", err)
	}
	if t.Token == "" {
		return "", errors.New("netwatch: console Tailscale : réponse sans jeton")
	}
	a.token, a.expires = t.Token, a.now().Add(time.Duration(t.Expires)*time.Second-time.Minute)
	return a.token, nil
}

func readOnlyScopes(scopes []string) error {
	if len(scopes) == 0 || slices.ContainsFunc(scopes, func(s string) bool { return !strings.HasSuffix(s, ":read") }) {
		return ErrTooPowerful
	}
	return nil
}

func (a *API) get(ctx context.Context, path string, into any) error {
	tok, err := a.auth(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/tailnet/-/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return a.do(req, into)
}

type apiDevice struct {
	ID               string   `json:"nodeId"`
	Name             string   `json:"name"`
	Authorized       *bool    `json:"authorized"`
	UpdateAvailable  bool     `json:"updateAvailable"`
	AdvertisedRoutes []string `json:"advertisedRoutes"`
	EnabledRoutes    []string `json:"enabledRoutes"`
}

type apiPolicy struct {
	Grants []struct {
		Src, Dst, IP []string
	} `json:"grants"`
	ACLs []struct {
		Action   string
		Src, Dst []string
	} `json:"acls"`
}

func shortName(s string) string { n, _, _ := strings.Cut(s, "."); return n }

// Read lit la console ; une seule lecture manquée est une erreur.
func (a *API) Read(ctx context.Context) (*Console, error) {
	now := a.now()
	c := &Console{At: now}
	var devs struct {
		Devices []apiDevice `json:"devices"`
	}
	if err := a.get(ctx, "devices?fields=all", &devs); err != nil {
		return nil, err
	}
	for _, d := range devs.Devices {
		name := shortName(d.Name)
		if d.Authorized != nil && !*d.Authorized {
			c.Waiting = append(c.Waiting, Waiting{ID: d.ID, Name: name})
		}
		if d.UpdateAvailable {
			c.Outdated = append(c.Outdated, name)
		}
		for _, r := range d.AdvertisedRoutes {
			if slices.Contains(d.EnabledRoutes, r) {
				continue
			}
			p := Pending{Device: name, Route: r}
			if r == "0.0.0.0/0" || r == "::/0" {
				p.Route = ""
			}
			if !slices.Contains(c.Pending, p) {
				c.Pending = append(c.Pending, p)
			}
		}
	}
	var pol apiPolicy
	if err := a.get(ctx, "acl", &pol); err != nil {
		return nil, err
	}
	c.OpenAll = pol.openAll()
	var set struct {
		Approval *bool `json:"devicesApprovalOn"`
	}
	if err := a.get(ctx, "settings", &set); err != nil {
		return nil, err
	}
	if set.Approval == nil {
		return nil, errors.New("netwatch: console Tailscale : réglages sans devicesApprovalOn")
	}
	c.Approval = *set.Approval
	var logs struct {
		Logs []apiEvent `json:"logs"`
	}
	q := url.Values{"start": {now.Add(-eventWindow).UTC().Format(time.RFC3339)}, "end": {now.UTC().Format(time.RFC3339)}}
	if err := a.get(ctx, "logging/configuration?"+q.Encode(), &logs); err != nil {
		return nil, err
	}
	c.Events = groupEvents(logs.Logs)
	return c, nil
}

// openAll : une règle laisse tout le monde joindre tout, sur tous les ports.
func (p apiPolicy) openAll() bool {
	all := func(l []string, v ...string) bool {
		return slices.ContainsFunc(l, func(s string) bool { return slices.Contains(v, s) })
	}
	for _, g := range p.Grants {
		if all(g.Src, "*", "autogroup:member") && all(g.Dst, "*") && all(g.IP, "*", "*:*") {
			return true
		}
	}
	for _, r := range p.ACLs {
		if r.Action == "accept" && all(r.Src, "*", "autogroup:member") && all(r.Dst, "*:*") {
			return true
		}
	}
	return false
}

type apiEvent struct {
	At     time.Time `json:"eventTime"`
	Group  string    `json:"eventGroupID"`
	Action string    `json:"action"`
	Actor  struct {
		Type    string `json:"type"`
		Login   string `json:"loginName"`
		Display string `json:"displayName"`
	} `json:"actor"`
	Target struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Property string `json:"property"`
	} `json:"target"`
}

// describe met un événement en clair. "" : détail sans intérêt (un jeton de
// lecture de Jarvis, le nom ou l'échéance posés à l'arrivée d'un appareil).
func (e apiEvent) describe() (what string, sensitive bool) {
	name, t, p := shortName(e.Target.Name), e.Target.Type, e.Target.Property
	switch {
	case t == "OAUTH_ACCESS_TOKEN", p == "MACHINE_NAME", p == "KEY_EXPIRY_TIME":
		return "", false
	case t == "NODE" && e.Action == "CREATE":
		return name + " ajouté au réseau", false // déjà signalé comme nouvel appareil
	case t == "NODE" && e.Action == "DELETE":
		return name + " retiré du réseau", true
	case t == "NODE" && e.Action == "LOGIN":
		return name + " s'est connecté", false
	case t == "NODE" && p == "KEY_EXPIRY" && e.Action == "DISABLE":
		return "l'accès de " + name + " n'expire plus", true
	case t == "NODE" && p == "KEY_EXPIRY":
		return "l'accès de " + name + " expire de nouveau", false
	case t == "NODE" && (p == "AUTO_APPROVED_ROUTES" || p == "ALLOWED_IPS"):
		return "réseaux ouverts par " + name + " modifiés", true
	case t == "ADMIN_CONSOLE":
		return "connexion à la console d'administration", false
	case t == "API_KEY":
		return "clé d'accès à Tailscale : " + action(e.Action), true
	case t == "USER":
		return "utilisateur : " + action(e.Action), true
	case t == "TAILNET" && e.Action == "CREATE":
		return "réseau créé", false
	}
	// Tout le reste (règles d'accès, réglages…) : signalé, même inconnu.
	return "réglage " + strings.ToLower(strings.TrimSpace(cmp.Or(p, t))+" : ") + action(e.Action), true
}

func action(a string) string {
	switch a {
	case "CREATE":
		return "création"
	case "UPDATE":
		return "modification"
	case "DELETE":
		return "suppression"
	case "ENABLE":
		return "activé"
	case "DISABLE":
		return "désactivé"
	}
	return strings.ToLower(a)
}

// groupEvents : une ligne par geste (eventGroupID), du plus récent au plus
// ancien.
func groupEvents(in []apiEvent) []Event {
	byID := map[string]*Event{}
	var order []string
	for _, e := range in {
		what, sensitive := e.describe()
		if what == "" {
			continue
		}
		id := cmp.Or(e.Group, e.At.Format(time.RFC3339Nano))
		g := byID[id]
		if g == nil {
			g = &Event{ID: id, At: e.At, Who: cmp.Or(e.Actor.Login, e.Actor.Display, e.Actor.Type)}
			byID[id] = g
			order = append(order, id)
		}
		if !strings.Contains(g.What, what) {
			g.What = strings.TrimPrefix(g.What+" ; "+what, " ; ")
		}
		g.Sensitive = g.Sensitive || sensitive
	}
	out := make([]Event, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	slices.SortStableFunc(out, func(a, b Event) int { return b.At.Compare(a.At) })
	return out
}

const (
	consoleEvery = 15 * time.Minute
	// consoleStale : au-delà, une console illisible devient un constat.
	consoleStale = 3 * time.Hour
)

// WithConsole complète le client local par la console, lue moins souvent.
// Console injoignable : la dernière lecture sert encore, puis un constat le
// dit — jamais un silence.
type WithConsole struct {
	Local Prober
	API   interface {
		Read(context.Context) (*Console, error)
	}
	Now func() time.Time
	Log func(string, ...any)

	mu    sync.Mutex
	last  *Console
	next  time.Time
	since time.Time // premier échec de suite
	err   error
}

func (w *WithConsole) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// Snapshot : l'état local, et la console.
func (w *WithConsole) Snapshot(ctx context.Context) (Snapshot, error) {
	s, err := w.Local.Snapshot(ctx)
	if err != nil {
		return s, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if now := w.now(); !now.Before(w.next) {
		c, err := w.API.Read(ctx)
		if err != nil && ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return s, ctx.Err()
		}
		w.err = err
		if err == nil {
			w.last, w.next, w.since = c, now.Add(consoleEvery), time.Time{}
		} else {
			w.next = now.Add(consoleEvery / 3)
			if w.since.IsZero() {
				w.since = now
			}
			if w.Log != nil {
				w.Log("%v", err)
			}
		}
	}
	s.Console = w.last
	if w.err != nil && (errors.Is(w.err, ErrTooPowerful) || w.now().Sub(w.since) >= consoleStale) {
		s.ConsoleErr = w.err.Error()
	}
	return s, nil
}
