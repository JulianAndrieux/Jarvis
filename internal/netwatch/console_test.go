package netwatch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Réponses réelles de l'API v2, réduites et anonymisées.
var apiAnswers = map[string]string{
	"devices": `{"devices":[{"name":"pc.x.ts.net","authorized":true,"advertisedRoutes":["192.168.1.0/24"],"enabledRoutes":["192.168.1.0/24"]},
 {"nodeId":"m","name":"mac.x.ts.net","authorized":false,"updateAvailable":true,"advertisedRoutes":["0.0.0.0/0","::/0"],"enabledRoutes":[]}]}`,
	"acl":      `{"grants":[{"src":["*"],"dst":["*"],"ip":["*"]}]}`,
	"settings": `{"devicesApprovalOn":false}`,
	"logging/configuration": `{"logs":[
 {"eventTime":"2027-01-01T10:00:00Z","eventGroupID":"g1","action":"UPDATE","actor":{"type":"USER","loginName":"moi@x"},"target":{"type":"NODE","name":"tel.x.ts.net","property":"MACHINE_NAME"}},
 {"eventTime":"2027-01-01T10:00:00Z","eventGroupID":"g1","action":"CREATE","actor":{"type":"USER","loginName":"moi@x"},"target":{"type":"NODE","name":"tel.x.ts.net"}},
 {"eventTime":"2027-01-01T11:00:00Z","eventGroupID":"g2","action":"CREATE","actor":{"type":"OAUTH_CLIENT"},"target":{"type":"OAUTH_ACCESS_TOKEN"}},
 {"eventTime":"2027-01-01T12:00:00Z","eventGroupID":"g3","action":"DISABLE","actor":{"type":"USER","loginName":"moi@x"},"target":{"type":"NODE","name":"mac.x.ts.net","property":"KEY_EXPIRY"}},
 {"eventTime":"2027-01-01T13:00:00Z","eventGroupID":"g4","action":"UPDATE","actor":{"type":"USER","loginName":"moi@x"},"target":{"type":"TAILNET","name":"x","property":"INCONNU"}}]}`,
}

const secretForTest = "tskey-client-faux-secret"

func fakeConsole(t *testing.T, scope string, change map[string]string) (*API, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/v2/oauth/token" {
			if r.FormValue("client_secret") != secretForTest {
				w.WriteHeader(http.StatusUnauthorized)
			}
			io.WriteString(w, `{"access_token":"jeton","expires_in":3600,"scope":"`+scope+`"}`)
			return
		}
		k := strings.TrimPrefix(r.URL.Path, "/api/v2/tailnet/-/")
		v, changed := change[k]
		if r.Header.Get("Authorization") != "Bearer jeton" || (changed && v == "") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, secretForTest)
			return
		}
		if !changed {
			v = apiAnswers[k]
		}
		io.WriteString(w, v)
	}))
	t.Cleanup(srv.Close)
	return &API{Credentials: Credentials{"faux", secretForTest}, Base: srv.URL, Now: func() time.Time { return t0 }}, &calls
}

func TestAPI_Read(t *testing.T) {
	a, _ := fakeConsole(t, "all:read", nil)
	c, err := a.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !c.OpenAll || c.Approval || !slices.Equal(c.Waiting, []Waiting{{"m", "mac"}}) || !slices.Equal(c.Outdated, []string{"mac"}) || !slices.Equal(c.Pending, []Pending{{Device: "mac"}}) {
		t.Errorf("%+v", c)
	}
	var got []string
	for _, e := range c.Events {
		got = append(got, e.ID+" "+e.What)
	}
	if want := []string{"g4 réglage inconnu : modification", "g3 l'accès de mac n'expire plus", "g1 tel ajouté au réseau"}; !slices.Equal(got, want) {
		t.Errorf("journal %q", got)
	}
	if !c.Events[0].Sensitive || !c.Events[1].Sensitive || c.Events[2].Sensitive {
		t.Errorf("gestes signalés : %+v", c.Events)
	}
}

// Norme : hors du jeton, Jarvis ne fait que lire la console.
func TestAPI_OnlyReads(t *testing.T) {
	a, calls := fakeConsole(t, "all:read", nil)
	a.Read(context.Background())
	a.Read(context.Background())
	tokens := 0
	for _, c := range *calls {
		if c == "POST /api/v2/oauth/token" {
			tokens++
		} else if !strings.HasPrefix(c, "GET ") {
			t.Errorf("requête %q", c)
		}
	}
	if tokens != 1 {
		t.Errorf("%d jetons demandés, veut 1", tokens)
	}
}

func TestAPI_RefusesAKeyThatCanWrite(t *testing.T) {
	for _, scope := range []string{"all", "devices:core:read policy_file", ""} {
		a, calls := fakeConsole(t, scope, nil)
		if _, err := a.Read(context.Background()); !errors.Is(err, ErrTooPowerful) {
			t.Errorf("droits %q : %v", scope, err)
		}
		if len(*calls) != 1 {
			t.Errorf("droits %q : clé utilisée quand même", scope)
		}
	}
}

func TestAPI_PartialIsAnErrorAndHidesTheSecret(t *testing.T) {
	for k := range apiAnswers {
		for _, v := range []string{"", "pas du json"} {
			a, _ := fakeConsole(t, "all:read", map[string]string{k: v})
			if _, err := a.Read(context.Background()); err == nil || strings.Contains(err.Error(), secretForTest) {
				t.Errorf("%s = %q : %v", k, v, err)
			}
		}
	}
}

func TestPolicy_OpenAll(t *testing.T) {
	for body, want := range map[string]bool{
		`{"acls":[{"action":"accept","src":["*"],"dst":["*:*"]}]}`:         true,
		`{"acls":[{"action":"accept","src":["*"],"dst":["pc:8090"]}]}`:     false,
		`{"grants":[{"src":["*"],"dst":["*"],"ip":["tcp:443"]}]}`:          false,
		`{"grants":[{"src":["autogroup:member"],"dst":["*"],"ip":["*"]}]}`: true,
		`{}`: false,
	} {
		a, _ := fakeConsole(t, "all:read", map[string]string{"acl": body})
		c, err := a.Read(context.Background())
		if err != nil || c.OpenAll != want {
			t.Errorf("%s : %v %v", body, c, err)
		}
	}
}

func TestLoadCredentials(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.json")
	if _, ok, err := LoadCredentials(p); ok || err != nil {
		t.Errorf("absent : %v %v", ok, err)
	}
	os.WriteFile(p, []byte(`{"client_id":"a"}`), 0o600)
	if _, ok, err := LoadCredentials(p); ok || err == nil {
		t.Error("incomplet accepté")
	}
	os.WriteFile(p, []byte(`{"client_id":"a","client_secret":"b"}`), 0o600)
	if c, ok, err := LoadCredentials(p); !ok || err != nil || c.ClientSecret != "b" {
		t.Errorf("%v %v", ok, err)
	}
}

type stubConsole struct {
	c   *Console
	err error
	n   int
}

func (s *stubConsole) Read(context.Context) (*Console, error) { s.n++; return s.c, s.err }

func TestWithConsole_KeepsLastReadThenSaysSo(t *testing.T) {
	now, api := t0, &stubConsole{c: &Console{Approval: true}}
	w := &WithConsole{Local: &fakeProber{snap: healthy()}, API: api, Now: func() time.Time { return now }}
	ctx := context.Background()
	w.Snapshot(ctx)
	if s, _ := w.Snapshot(ctx); api.n != 1 || s.Console == nil {
		t.Errorf("%d lectures, %+v", api.n, s.Console)
	}
	api.err = errors.New("panne")
	now = now.Add(consoleEvery)
	if s, err := w.Snapshot(ctx); err != nil || s.Console == nil || s.ConsoleErr != "" {
		t.Errorf("panne courte : %+v %v", s, err)
	}
	now = now.Add(consoleStale)
	if s, _ := w.Snapshot(ctx); s.ConsoleErr == "" {
		t.Error("panne longue passée sous silence")
	}
	api.err = nil
	now = now.Add(consoleEvery)
	if s, _ := w.Snapshot(ctx); s.ConsoleErr != "" {
		t.Error("panne finie encore signalée")
	}
}

func TestWatcher_AlertsOnNewConsoleChanges(t *testing.T) {
	p := &fakeProber{snap: healthy()}
	w, got := newWatcher(t, p, "")
	ctx := context.Background()
	w.Check(ctx) // sans console
	p.snap.Console = &Console{Approval: true, Events: []Event{{ID: "1", Sensitive: true}}}
	w.Check(ctx)
	expectAlerts(t, "première lecture du journal", got)
	p.snap.Console = &Console{Approval: true, Events: []Event{{ID: "3"}, {ID: "2", Sensitive: true}, {ID: "1", Sensitive: true}}}
	w.Check(ctx)
	w.Check(ctx)
	expectAlerts(t, "nouveau geste", got, "Changement dans Tailscale")
}
