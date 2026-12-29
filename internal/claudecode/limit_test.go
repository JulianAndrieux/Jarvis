package claudecode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
	"github.com/JulianAndrieux/Jarvis/internal/usagelimit"
)

// Le texte réel vu le 20/12/2026.
const realLimit = "You've hit your 5-hour limit · resets 6:40pm (Europe/Luxembourg) · out of usage credits"

func lux(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Luxembourg")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestParseUsageLimit_RealMessageWithReset(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC) // 16:00 au Luxembourg
	e, ok := ParseUsageLimit(realLimit, now)
	if !ok {
		t.Fatal("message réel non reconnu")
	}
	if want := time.Date(2026, 12, 20, 17, 40, 0, 0, time.UTC); !e.ResetAt.Equal(want) {
		t.Errorf("ResetAt = %v, want %v", e.ResetAt, want)
	}
	if e.Text != realLimit {
		t.Errorf("Text = %q", e.Text)
	}
}

func TestParseUsageLimit_ResetAlreadyPassedIsTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 20, 19, 0, 0, 0, lux(t))
	e, ok := ParseUsageLimit(realLimit, now)
	if !ok {
		t.Fatal("non reconnu")
	}
	if want := time.Date(2026, 12, 21, 18, 40, 0, 0, lux(t)); !e.ResetAt.Equal(want) {
		t.Errorf("ResetAt = %v, want %v", e.ResetAt, want)
	}
}

func TestParseUsageLimit_WithoutHour(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	for _, text := range []string{"You've hit your 5-hour limit · out of usage credits", "You're out of usage credits", "Claude usage limit reached."} {
		e, ok := ParseUsageLimit(text, now)
		if !ok {
			t.Errorf("%q non reconnu", text)
			continue
		}
		if !e.ResetAt.IsZero() {
			t.Errorf("%q : ResetAt = %v, want zero", text, e.ResetAt)
		}
	}
}

func TestParseUsageLimit_ZoneTakenIntoAccount(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	e, ok := ParseUsageLimit(strings.Replace(realLimit, "Europe/Luxembourg", "America/New_York", 1), now)
	if !ok {
		t.Fatal("non reconnu")
	}
	if want := time.Date(2026, 12, 20, 23, 40, 0, 0, time.UTC); !e.ResetAt.Equal(want) {
		t.Errorf("ResetAt = %v, want %v", e.ResetAt, want)
	}
	// Sans fuseau : celui de now.
	e, _ = ParseUsageLimit("You've hit your limit · resets 6:40pm", time.Date(2026, 12, 20, 10, 0, 0, 0, lux(t)))
	if want := time.Date(2026, 12, 20, 18, 40, 0, 0, lux(t)); !e.ResetAt.Equal(want) {
		t.Errorf("sans fuseau : ResetAt = %v, want %v", e.ResetAt, want)
	}
}

func TestParseUsageLimit_NoonMidnightAnd24h(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 30, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"resets 12am (UTC)":  time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
		"resets 12pm (UTC)":  time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
		"resets 18:40 (UTC)": time.Date(2026, 12, 20, 18, 40, 0, 0, time.UTC),
		"resets 7am (UTC)":   time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC),
	} {
		e, ok := ParseUsageLimit("You've hit your 5-hour limit · "+in, now)
		if !ok || !e.ResetAt.Equal(want) {
			t.Errorf("%q : %v, %v ; want %v", in, e, ok, want)
		}
	}
}

func TestParseUsageLimit_IgnoresOtherErrors(t *testing.T) {
	for _, text := range []string{
		"Invalid API key · Please run /login",
		"claude code : session en échec (error_max_turns)",
		"J'ai ajouté un test du rate limit de l'API dans limiter.go",
		"",
	} {
		if _, ok := ParseUsageLimit(text, time.Now()); ok {
			t.Errorf("%q reconnu à tort", text)
		}
	}
}

func fakeClaude(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat > /dev/null\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestCLI_UsageLimitInResultIsTyped(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	tr := &usagelimit.Tracker{Now: func() time.Time { return now }}
	bin := fakeClaude(t, "cat <<'EOF'\n"+`{"type":"result","subtype":"success","is_error":true,"result":"`+realLimit+`"}`+"\nEOF\n")
	_, err := CLI{Binary: bin, Now: func() time.Time { return now }, Limits: tr}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, func(tickets.AgentStep) {})
	le, ok := usagelimit.As(err)
	if !ok {
		t.Fatalf("err = %v, want a usage limit", err)
	}
	reset := time.Date(2026, 12, 20, 17, 40, 0, 0, time.UTC)
	if !le.ResetAt.Equal(reset) {
		t.Errorf("ResetAt = %v", le.ResetAt)
	}
	if u, ok := tr.Until(); !ok || !u.Equal(reset.Add(2*time.Minute)) {
		t.Errorf("tracker = %v, %v", u, ok)
	}
	var target *ErrUsageLimit
	if !errors.As(err, &target) {
		t.Error("alias ErrUsageLimit non utilisable avec errors.As")
	}
}

func TestCLI_UsageLimitOnStderrIsTyped(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	bin := fakeClaude(t, "echo \""+realLimit+"\" >&2\nexit 1\n")
	_, err := CLI{Binary: bin, Now: func() time.Time { return now }}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, func(tickets.AgentStep) {})
	if le, ok := usagelimit.As(err); !ok || le.ResetAt.IsZero() {
		t.Fatalf("err = %v, want a usage limit with its reset", err)
	}
	// Une autre erreur reste brute.
	other := fakeClaude(t, "echo 'Invalid API key' >&2\nexit 1\n")
	_, err = CLI{Binary: other}.Run(context.Background(), Request{Dir: t.TempDir(), Prompt: "x"}, func(tickets.AgentStep) {})
	if _, ok := usagelimit.As(err); ok || err == nil {
		t.Errorf("err = %v, want a plain error", err)
	}
}

func TestParse_FailedResultUsesLastClaudeText(t *testing.T) {
	in := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + realLimit + `"}]}}
{"type":"result","subtype":"success","is_error":true,"result":""}
`
	_, err := parse(strings.NewReader(in), "/", func(tickets.AgentStep) {})
	if err == nil || !strings.Contains(err.Error(), "out of usage credits") {
		t.Errorf("err = %v, want the last text of Claude", err)
	}
}
