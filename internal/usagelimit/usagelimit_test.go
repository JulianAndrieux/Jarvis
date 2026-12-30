package usagelimit

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestResumeAt_KnownResetAddsMargin(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	reset := now.Add(2*time.Hour + 40*time.Minute)
	if got := ResumeAt(&Error{ResetAt: reset}, now); !got.Equal(reset.Add(2 * time.Minute)) {
		t.Errorf("ResumeAt = %v, want reset + 2 min", got)
	}
}

func TestResumeAt_UnknownOrPastRetriesIn30Min(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	for name, e := range map[string]*Error{
		"inconnue": {},
		"passée":   {ResetAt: now.Add(-time.Hour)},
		"nil":      nil,
	} {
		if got := ResumeAt(e, now); !got.Equal(now.Add(30 * time.Minute)) {
			t.Errorf("%s: ResumeAt = %v, want now + 30 min", name, got)
		}
	}
}

func TestAs_FindsWrappedError(t *testing.T) {
	e := &Error{Text: "You've hit your limit"}
	got, ok := As(fmt.Errorf("analyse : %w", e))
	if !ok || got != e {
		t.Errorf("As = %v, %v", got, ok)
	}
	if _, ok := As(errors.New("autre")); ok {
		t.Error("As(autre) = true")
	}
	if !strings.Contains(e.Error(), "limite d'usage") || !strings.Contains(e.Error(), e.Text) {
		t.Errorf("Error() = %q", e.Error())
	}
}

func TestTracker_KeepsLatestAndExpires(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	tr := &Tracker{Now: func() time.Time { return now }}
	if _, ok := tr.Until(); ok {
		t.Fatal("tracker neuf en pause")
	}
	late, early := now.Add(time.Hour), now.Add(10*time.Minute)
	tr.Pause(late)
	tr.Pause(early)
	if u, ok := tr.Until(); !ok || !u.Equal(late) {
		t.Errorf("Until = %v, %v, want the latest %v", u, ok, late)
	}
	now = now.Add(2 * time.Hour)
	if _, ok := tr.Until(); ok {
		t.Error("pause passée encore active")
	}
	now = now.Add(-2 * time.Hour)
	tr.Clear()
	if _, ok := tr.Until(); ok {
		t.Error("Clear sans effet")
	}
}

func TestTracker_NilIsSafe(t *testing.T) {
	var tr *Tracker
	tr.Pause(time.Now().Add(time.Hour))
	tr.Clear()
	if _, ok := tr.Until(); ok {
		t.Error("nil tracker en pause")
	}
}

func TestMessage_WithAndWithoutReset(t *testing.T) {
	now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.Local)
	reset := time.Date(2026, 12, 20, 18, 38, 0, 0, time.Local)
	if got, want := Message(&Error{ResetAt: reset}, now), "Limite d'usage de Claude atteinte, de nouveau disponible vers 18:40"; got != want {
		t.Errorf("Message = %q, want %q", got, want)
	}
	got := Message(&Error{}, now)
	if !strings.HasPrefix(got, "Limite d'usage de Claude atteinte") || !strings.Contains(got, "inconnue") || !strings.Contains(got, "15:30") {
		t.Errorf("Message sans heure = %q", got)
	}
	if Clock(reset) != "18:38" {
		t.Errorf("Clock = %q", Clock(reset))
	}
}
