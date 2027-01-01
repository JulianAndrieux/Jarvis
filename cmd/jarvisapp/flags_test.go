package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// goldenHome : le dossier personnel sous lequel testdata/flags.golden a été
// produit (les défauts qui en dépendent s'affichent sous ce chemin). Le
// golden a été écrit par le code d'avant le découpage (audit QUA-02) :
//
//	HOME=/home/jarvis-test go run ./cmd/jarvisapp -h  (première ligne retirée)
//
// Un flag ajouté exprès : régénérer le golden de la même façon, et le relire.
const goldenHome = "/home/jarvis-test"

func TestRegisterFlags_MatchesGolden(t *testing.T) {
	t.Setenv("HOME", goldenHome)
	fs := flag.NewFlagSet("jarvisapp", flag.ContinueOnError)
	registerFlags(fs)
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	fs.PrintDefaults()
	want, err := os.ReadFile(filepath.Join("testdata", "flags.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(buf.Bytes(), want) {
		return
	}
	got, exp := strings.Split(buf.String(), "\n"), strings.Split(string(want), "\n")
	for i := 0; i < len(got) || i < len(exp); i++ {
		var g, e string
		if i < len(got) {
			g = got[i]
		}
		if i < len(exp) {
			e = exp[i]
		}
		if g != e {
			t.Fatalf("ligne %d :\n obtenu : %q\n attendu : %q\nun nom, un défaut ou une aide de flag a changé : deploy.OverrideFlags relance le binaire avec ces noms", i+1, g, e)
		}
	}
}

func TestRegisterFlags_DoesNotTouchCommandLine(t *testing.T) {
	a := registerFlags(flag.NewFlagSet("a", flag.ContinueOnError))
	b := registerFlags(flag.NewFlagSet("b", flag.ContinueOnError))
	if a == b {
		t.Fatal("deux enregistrements rendent la même structure")
	}
	if flag.CommandLine.Lookup("vlm-url") != nil {
		t.Fatal("registerFlags a écrit dans flag.CommandLine")
	}
}

func TestRegisterFlags_ParsesIntoDomains(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	f := registerFlags(fs)
	err := fs.Parse([]string{"--vlm-url", "http://v", "--llm-model", "m", "--mongo-db", "d",
		"--agent-dev=false", "--ticket-pickup", "0s", "--assistant-web=false", "--mail-days", "3",
		"--collect-per-tag", "4", "--monitor=false", "--notifications=false", "--backup-keep", "5",
		"--watch-dir", "/w", "--sandbox", "off", "--addr", "127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]bool{
		"vlm-url":         f.Models.VLMURL == "http://v",
		"llm-model":       f.Models.LLMModel == "m",
		"mongo-db":        f.Mongo.DB == "d",
		"agent-dev":       !f.Agent.Dev,
		"ticket-pickup":   f.Tickets.Pickup == 0,
		"assistant-web":   !f.Assistant.Web,
		"mail-days":       f.Mail.Days == 3,
		"collect-per-tag": f.Markets.PerTag == 4,
		"monitor":         !f.Monitor.On,
		"notifications":   !f.Notify.On,
		"backup-keep":     f.Backup.Keep == 5,
		"watch-dir":       f.Docs.WatchDir == "/w",
		"sandbox":         f.Sandbox.Mode == "off",
		"addr":            f.HTTP.Addr == "127.0.0.1:1",
	}
	for name, ok := range checks {
		if !ok {
			t.Errorf("--%s mal rangé", name)
		}
	}
}

func TestAppFlags_Check(t *testing.T) {
	valid := func() *appFlags {
		f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
		f.Models.VLMURL, f.Models.VLMModel = "http://v", "v"
		f.Models.LLMURL, f.Models.LLMModel = "http://l", "l"
		return f
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, tc := range []struct {
		name    string
		edit    func(*appFlags)
		env     map[string]string
		want    string
		wantErr string
	}{
		{name: "vlm", edit: func(f *appFlags) { f.Models.VLMURL = "" }, env: map[string]string{"MONGO_URI": "m"}, wantErr: "--vlm-url et --vlm-model sont requis"},
		{name: "llm", edit: func(f *appFlags) { f.Models.LLMModel = "" }, env: map[string]string{"MONGO_URI": "m"}, wantErr: "--llm-url et --llm-model sont requis"},
		{name: "mongo absent", edit: func(*appFlags) {}, wantErr: "MONGO_URI (ou --mongo-uri) est requis (les jobs sont persistés dans MongoDB)"},
		{name: "mongo env", edit: func(*appFlags) {}, env: map[string]string{"MONGO_URI": "env"}, want: "env"},
		{name: "mongo flag", edit: func(f *appFlags) { f.Mongo.URI = "flag" }, env: map[string]string{"MONGO_URI": "env"}, want: "flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := valid()
			tc.edit(f)
			got, err := f.check(env(tc.env))
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("erreur = %v, attendu %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("check = %q, %v ; attendu %q", got, err, tc.want)
			}
		})
	}
}

func TestAppFlags_Resolve(t *testing.T) {
	f := registerFlags(flag.NewFlagSet("x", flag.ContinueOnError))
	f.Models.LLMURL, f.Models.LLMModel = "http://l", "l"
	f.resolve("/h")
	if f.Agent.URL != "http://l" || f.Agent.Model != "l" {
		t.Errorf("agent : %q %q", f.Agent.URL, f.Agent.Model)
	}
	if f.Mongo.FallbackMarker != "/h/.jarvis/db-fallback.json" {
		t.Errorf("marqueur de repli : %q", f.Mongo.FallbackMarker)
	}
	if f.Agent.DeployMarker != "/h/.jarvis/deploy.json" {
		t.Errorf("marqueur de déploiement : %q", f.Agent.DeployMarker)
	}

	g := registerFlags(flag.NewFlagSet("y", flag.ContinueOnError))
	g.Models.LLMURL, g.Models.LLMModel = "http://l", "l"
	g.Agent.URL, g.Agent.Model = "http://a", "a"
	g.Mongo.FallbackMarker, g.Agent.DeployMarker = "/fb", "/dm"
	g.resolve("/h")
	if g.Agent.URL != "http://a" || g.Agent.Model != "a" || g.Mongo.FallbackMarker != "/fb" || g.Agent.DeployMarker != "/dm" {
		t.Errorf("valeurs explicites écrasées : %+v %+v", g.Agent, g.Mongo.FallbackMarker)
	}
}

func TestWorktreesRoot(t *testing.T) {
	if got := worktreesRoot("", "/h"); got != "/h/.jarvis/worktrees" {
		t.Errorf("défaut : %q", got)
	}
	if got := worktreesRoot("/w", "/h"); got != "/w" {
		t.Errorf("explicite : %q", got)
	}
}
