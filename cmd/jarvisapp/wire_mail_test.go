package main

import (
	"context"
	"testing"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/gate"
	"github.com/JulianAndrieux/Jarvis/internal/mail"
	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

func TestNewMailService(t *testing.T) {
	stager := &changes.Stager{}
	svc := newMailService(mailDeps{
		Flags: mailFlags{Config: "/m.json", Interval: 2 * time.Minute, Days: 9}, WorkDir: "/w", LLMModel: "qwen",
		Store: mail.NewFakeStore(), Stager: stager, Agents: testAgentRegistry(t), Gate: gate.New(1),
	})
	if svc.Stager != stager || svc.ConfigPath != "/m.json" || svc.Interval != 2*time.Minute {
		t.Errorf("réglages : %+v", svc)
	}
	if svc.Syncer.Days != 9 || svc.Triager.Model != "qwen" || svc.Payments.WorkDir != "/w" || svc.Payments.Model != "qwen" {
		t.Errorf("relève, tri ou paiements mal réglés")
	}
	if svc.Acquire == nil || svc.ConnectDrafts == nil || svc.Triager.Prompt == nil {
		t.Error("file, brouillons ou prompt absent")
	}
}

func TestEnvFairAcquire_DefaultsToLocal(t *testing.T) {
	g := gate.New(1)
	acquire := envFairAcquire(g)
	for _, ctx := range []context.Context{context.Background(), tenancy.WithScope(context.Background(), tenancy.System("autre"))} {
		release, err := acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		release() // la porte est rendue : l'acquisition suivante aboutit
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := acquire(ctx)
	if err != nil {
		t.Fatalf("porte non rendue : %v", err)
	}
	release()
}

func TestNewCalendarService(t *testing.T) {
	if newCalendarService(mailFlags{}, secretbox.Key{}) != nil {
		t.Error("agenda sans configuration")
	}
	key := secretbox.Key{1}
	c := newCalendarService(mailFlags{CalendarConfig: "/c.json", CalendarInterval: time.Minute}, key)
	if c == nil || c.ConfigPath != "/c.json" || c.Interval != time.Minute || c.Key != key {
		t.Errorf("%+v", c)
	}
}
