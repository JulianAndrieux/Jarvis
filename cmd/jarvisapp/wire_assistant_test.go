package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/assistant"
	"github.com/JulianAndrieux/Jarvis/internal/formats"
	"github.com/JulianAndrieux/Jarvis/internal/notify"
	"github.com/JulianAndrieux/Jarvis/internal/webapp"
)

func testAssistantStores() assistantStores {
	return assistantStores{
		Conversations: assistant.NewFakeStore(),
		Settings:      assistant.NewFakeSettingsStore(),
		Preferences:   assistant.NewFakePreferenceStore(),
	}
}

func TestNewAssistantService(t *testing.T) {
	st := testAssistantStores()
	hooks := &jobFinishHooks{}
	jobs := webapp.NewJobManager(webapp.NewFakeStore(), nil)
	svc := newAssistantService(assistantDeps{
		Stores: st, DefaultModel: "claude", Timeout: time.Minute, Jobs: jobs,
		Agents: testAgentRegistry(t), Validation: true, Hooks: hooks,
	})
	if !svc.Validation || svc.DefaultModel != "claude" || svc.Timeout != time.Minute {
		t.Errorf("réglages : %v %q %s", svc.Validation, svc.DefaultModel, svc.Timeout)
	}
	if svc.Preferences != st.Preferences || svc.Tools.Preferences != st.Preferences || svc.Settings != st.Settings {
		t.Error("préférences ou réglages non transmis")
	}
	if svc.OnReply != nil {
		t.Error("OnReply posé sans notifications")
	}
	if svc.Instructions == nil || svc.Documents == nil {
		t.Error("consignes ou documents absents")
	}
	exp, ok := svc.Tools.Files.Exporter.(*formats.LocalConverter)
	if !ok || exp.ProfileDir != filepath.Join(os.TempDir(), "jarvis-libreoffice-files") {
		t.Errorf("fichiers créés : %#v", svc.Tools.Files)
	}
	hooks.mu.RLock()
	n := len(hooks.fns)
	hooks.mu.RUnlock()
	if n != 1 {
		t.Errorf("abonnés à la fin des traitements : %d", n)
	}

	withNotify := newAssistantService(assistantDeps{Stores: st, Agents: testAgentRegistry(t), Notifier: &notify.Service{Store: notify.NewFakeStore()}})
	if withNotify.OnReply == nil || withNotify.Validation {
		t.Error("notifications ou validation mal câblées")
	}
}

func TestNewScheduler(t *testing.T) {
	st := assistant.NewFakeScheduleStore()
	svc := &assistant.Service{}
	s := newScheduler(svc, st, st.Directory(), nil, nil)
	if s.Location != time.Local || s.Service != svc || s.ScopeFor == nil || s.OnRun != nil {
		t.Errorf("%+v", s)
	}
	if newScheduler(svc, st, st.Directory(), nil, &notify.Service{Store: notify.NewFakeStore()}).OnRun == nil {
		t.Error("OnRun absent avec les notifications")
	}
}

func TestAssistantStartupLines(t *testing.T) {
	opts := []assistant.ModelOption{{Label: "Claude"}, {Label: "Qwen"}}
	got := assistantStartupLines(opts, "claude", "", true)
	if !reflect.DeepEqual(got, []string{"assistant activé (modèles proposés : Claude, Qwen ; par défaut claude)"}) {
		t.Errorf("sans Claude : %q", got)
	}
	got = assistantStartupLines(opts, "claude", "Claude Code /bin/claude, outils sur http://x", false)
	if len(got) != 3 || got[1] != "assistant : Claude Code /bin/claude, outils sur http://x" || !strings.HasSuffix(got[2], " : non") {
		t.Errorf("avec Claude : %q", got)
	}
	if got := assistantStartupLines(opts, "claude", "c", true); !strings.HasSuffix(got[2], " : oui") {
		t.Errorf("web : %q", got)
	}
}
