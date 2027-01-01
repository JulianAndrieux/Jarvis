package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"log/slog"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func decode(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	line := strings.TrimSpace(buf.String())
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("ligne non JSON %q : %v", line, err)
	}
	return m
}

func TestNew_JSONHasLevelAndMessage(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(&buf, FormatJSON)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("x")
	m := decode(t, &buf)
	if m["msg"] != "x" || m["level"] != "INFO" {
		t.Fatalf("ligne = %v", m)
	}
}

func TestNew_TextIsDefault(t *testing.T) {
	for _, f := range []string{"", FormatText} {
		var buf bytes.Buffer
		l, err := New(&buf, f)
		if err != nil {
			t.Fatal(err)
		}
		l.Info("x")
		out := buf.String()
		if !strings.Contains(out, "msg=x") {
			t.Fatalf("format %q : %q", f, out)
		}
		if json.Valid([]byte(strings.TrimSpace(out))) {
			t.Fatalf("format %q : sortie JSON inattendue", f)
		}
	}
}

func TestNew_UnknownFormat(t *testing.T) {
	var buf bytes.Buffer
	if _, err := New(&buf, "xml"); err == nil || !strings.Contains(err.Error(), "xml") {
		t.Fatalf("err = %v", err)
	}
}

func TestHandler_AddsScopeFromContext(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	ctx := tenancy.WithScope(context.Background(), tenancy.Scope{Env: "e1", User: "u1", Role: tenancy.RoleOwner})
	ctx = WithTicket(WithJob(ctx, "j1"), "t1")
	l.InfoContext(ctx, "m")
	m := decode(t, &buf)
	for k, want := range map[string]string{"env": "e1", "user": "u1", "job": "j1", "ticket": "t1"} {
		if m[k] != want {
			t.Errorf("%s = %v, attendu %s", k, m[k], want)
		}
	}
}

func TestHandler_OmitsEmpty(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	l.InfoContext(tenancy.WithScope(context.Background(), tenancy.System("e1")), "m")
	m := decode(t, &buf)
	if m["env"] != "e1" {
		t.Fatalf("env = %v", m["env"])
	}
	for _, k := range []string{"user", "job", "ticket"} {
		if _, ok := m[k]; ok {
			t.Errorf("clé %s inattendue", k)
		}
	}
	buf.Reset()
	l.InfoContext(context.Background(), "m")
	m = decode(t, &buf)
	for _, k := range []string{"env", "user", "job", "ticket"} {
		if _, ok := m[k]; ok {
			t.Errorf("clé %s inattendue sans portée", k)
		}
	}
}

func TestAttrs_NilContext(t *testing.T) {
	var ctx context.Context
	if a := Attrs(ctx); a != nil {
		t.Fatalf("Attrs(nil) = %v", a)
	}
}

func TestWithJob_EmptyIDKeepsContext(t *testing.T) {
	ctx := context.Background()
	if WithJob(ctx, "") != ctx || WithTicket(ctx, "") != ctx {
		t.Fatal("un id vide doit rendre le contexte tel quel")
	}
}

func TestHandler_WithAttrsKeepsContext(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	l.With("k", "v").InfoContext(WithJob(context.Background(), "j1"), "m")
	m := decode(t, &buf)
	if m["k"] != "v" || m["job"] != "j1" {
		t.Fatalf("ligne = %v", m)
	}
}

func TestHandler_WithGroupKeepsContext(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	l.WithGroup("g").InfoContext(WithJob(context.Background(), "j1"), "m")
	if !strings.Contains(buf.String(), `"j1"`) {
		t.Fatalf("job absent : %s", buf.String())
	}
}

func TestPrintf_FormatsMessage(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	Printf(l)("a %d", 1)
	if m := decode(t, &buf); m["msg"] != "a 1" {
		t.Fatalf("ligne = %v", m)
	}
	if Printf(nil) == nil {
		t.Fatal("Printf(nil) doit rendre une fonction")
	}
}

func TestSetDefault_RoutesStandardLog(t *testing.T) {
	old := slog.Default()
	t.Cleanup(func() { slog.SetDefault(old) })
	var buf bytes.Buffer
	l, _ := New(&buf, FormatJSON)
	slog.SetDefault(l)
	log.Printf("hello %s", "w")
	if m := decode(t, &buf); m["msg"] != "hello w" {
		t.Fatalf("ligne = %v", m)
	}
}
