package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/dbsync"
)

func TestDBChoiceMessage(t *testing.T) {
	for _, tc := range []struct {
		c    dbChoice
		want string
	}{
		{dbChoice{Local: true, Plan: dbsync.Plan{StartReplication: true}}, "base : locale, Atlas en réplique"},
		{dbChoice{Local: true}, "base : locale (réplication vers Atlas inactive)"},
		{dbChoice{Fallback: true, LocalErr: errors.New("refus")}, "ATTENTION — base locale injoignable (refus) : Atlas utilisé, réplication coupée ; la base locale sera resynchronisée depuis Atlas au prochain démarrage où elle répondra"},
		{dbChoice{}, "base : Atlas (pas de base locale configurée)"},
	} {
		if got := dbChoiceMessage(tc.c); got != tc.want {
			t.Errorf("%+v : %q, attendu %q", tc.c, got, tc.want)
		}
	}
}

func TestPlanBackups(t *testing.T) {
	p, err := planBackups(backupFlags{Time: "22:00", FullDays: 7, LightSkip: "a, b,"}, "/h")
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != "/h/.jarvis/backups" || p.FullDir != "/h/.jarvis/backups/complet" {
		t.Errorf("dossiers : %q %q", p.Dir, p.FullDir)
	}
	if p.Hour != 22 || p.Minute != 0 || p.FullHour != 23 {
		t.Errorf("heures : %d:%d, complète %d", p.Hour, p.Minute, p.FullHour)
	}
	if !reflect.DeepEqual(p.LightSkip, []string{"a", "b"}) {
		t.Errorf("collections allégées : %v", p.LightSkip)
	}

	p, err = planBackups(backupFlags{Time: "23:30", Dir: "/b"}, "/h")
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != "/b" || p.FullHour != 0 || p.Minute != 30 || p.LightSkip != nil {
		t.Errorf("%+v", p)
	}

	if _, err := planBackups(backupFlags{Time: "25:99"}, "/h"); err == nil || !strings.HasPrefix(err.Error(), "--backup-time : ") {
		t.Errorf("heure invalide : %v", err)
	}
}
