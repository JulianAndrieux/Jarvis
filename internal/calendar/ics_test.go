package calendar

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// paris : le fuseau « local » des tests (déterministe, quel que soit le
// fuseau de la machine qui les lance).
var paris = mustLoc("Europe/Paris")

func mustLoc(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parseFixture(t *testing.T, name string) []VEvent {
	t.Helper()
	evs, skipped, err := Parse(readFixture(t, name), paris)
	if err != nil {
		t.Fatalf("%s : %v", name, err)
	}
	if skipped != 0 {
		t.Fatalf("%s : %d événement(s) ignoré(s)", name, skipped)
	}
	return evs
}

func TestUnfold(t *testing.T) {
	// Repli par espace ou tabulation, CRLF comme LF.
	got := Unfold([]byte("A:un\r\n deux\r\nB:trois\n\tquatre\nC:cinq\r\n"))
	want := []string{"A:undeux", "B:troisquatre", "C:cinq"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Unfold = %q, veut %q", got, want)
	}
	// Une ligne repliée au milieu d'un caractère multi-octets (« é » =
	// C3 A9) est recollée octet par octet.
	raw := []byte("SUMMARY:caf\xc3\r\n \xa9 noir\r\n")
	if got := Unfold(raw); len(got) != 1 || got[0] != "SUMMARY:café noir" {
		t.Fatalf("Unfold multi-octets = %q", got)
	}
}

func TestParseLine(t *testing.T) {
	l, err := parseLine("DTSTART;TZID=Europe/Paris:20261103T100000")
	if err != nil || l.Name != "DTSTART" || l.Params["TZID"] != "Europe/Paris" || l.Value != "20261103T100000" {
		t.Fatalf("parseLine = %+v, %v", l, err)
	}
	// Paramètre entre guillemets contenant « : » et « ; ».
	l, err = parseLine(`ATTENDEE;CN="Dupont; Jean: RH";ROLE=REQ-PARTICIPANT:mailto:jean@example.org`)
	if err != nil || l.Name != "ATTENDEE" || l.Params["CN"] != "Dupont; Jean: RH" || l.Params["ROLE"] != "REQ-PARTICIPANT" || l.Value != "mailto:jean@example.org" {
		t.Fatalf("parseLine guillemets = %+v, %v", l, err)
	}
	l, err = parseLine("dtstart;value=date:20261103")
	if err != nil || l.Name != "DTSTART" || l.Params["VALUE"] != "DATE" {
		t.Fatalf("parseLine minuscules = %+v, %v", l, err)
	}
	if _, err := parseLine("SANS-DEUX-POINTS"); err == nil {
		t.Fatal("ligne sans « : » acceptée")
	}
}

func TestUnescape(t *testing.T) {
	got := unescape(`a\nb\Nc\,d\;e\\f`)
	if got != "a\nb\nc,d;e\\f" {
		t.Fatalf("unescape = %q", got)
	}
}

func TestParse_GoogleBasic(t *testing.T) {
	evs := parseFixture(t, "google_basic.ics")
	if len(evs) != 3 {
		t.Fatalf("%d VEVENT, veut 3", len(evs))
	}
	d := evs[0]
	if d.Summary != "Dentiste, contrôle annuel" || d.UID != "0a1b2c3d4e5f6a7b8c9d@google.com" {
		t.Errorf("titre/UID = %q / %q", d.Summary, d.UID)
	}
	if d.Description != "Apporter la carte vitale, l'ordonnance\nEt le dossier; merci." {
		t.Errorf("description = %q (l'alarme imbriquée ne doit pas l'écraser)", d.Description)
	}
	if d.Location != "Cabinet du Dr Martin, 12 rue de la Paix, 75002 Paris" {
		t.Errorf("lieu = %q", d.Location)
	}
	if want := time.Date(2026, 11, 19, 10, 0, 0, 0, paris); !d.Start.Equal(want) || d.Start.Location().String() != "Europe/Paris" {
		t.Errorf("début = %v", d.Start)
	}
	if d.End.Sub(d.Start) != time.Hour {
		t.Errorf("durée = %v", d.End.Sub(d.Start))
	}
	if !evs[1].Start.Equal(time.Date(2026, 11, 20, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("début UTC = %v", evs[1].Start)
	}
	if !strings.Contains(evs[2].Description, "façade, remplacement de l'ascenseur") || !strings.HasSuffix(evs[2].Description, "questions diverses.") {
		t.Errorf("description repliée = %q", evs[2].Description)
	}
}

func TestParse_Errors(t *testing.T) {
	if _, _, err := Parse([]byte("<html>pas un agenda</html>"), paris); err == nil {
		t.Fatal("un document qui n'est pas un VCALENDAR est accepté")
	}
	if _, _, err := Parse(nil, paris); err == nil {
		t.Fatal("un document vide est accepté")
	}
	// Un événement illisible est compté et ignoré ; les autres restent.
	data := "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:a\nDTSTART:pas-une-date\nSUMMARY:Cassé\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:b\nSUMMARY:Sans début\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:c\nDTSTART:20261103T100000Z\nSUMMARY:Bon\nEND:VEVENT\n" +
		"BEGIN:VEVENT\nUID:d\nDTSTART:20261104T100000Z\nSUMMARY:Jamais fermé\n"
	evs, skipped, err := Parse([]byte(data), paris)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Summary != "Bon" || skipped != 3 {
		t.Fatalf("événements = %+v, ignorés = %d", evs, skipped)
	}
}
