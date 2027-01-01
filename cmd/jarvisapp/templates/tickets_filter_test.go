package templates

import (
	"reflect"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/tickets"
)

func filterSample() []tickets.Ticket {
	return []tickets.Ticket{
		{ID: "a", Status: tickets.Deployed},
		{ID: "b", Status: tickets.Failed},
		{ID: "c", Status: tickets.Draft},
		{ID: "d", Status: tickets.Deployed},
		{ID: "e", Status: tickets.Cancelled},
	}
}

func ticketIDs(list []tickets.Ticket) []string {
	out := []string{}
	for _, t := range list {
		out = append(out, t.ID)
	}
	return out
}

func TestFilterTickets_DefaultHidesDeployedOnly(t *testing.T) {
	for _, v := range []string{"", "xyz"} {
		if got := ticketIDs(FilterTickets(filterSample(), v, "")); !reflect.DeepEqual(got, []string{"b", "c", "e"}) {
			t.Errorf("FilterTickets(%q) = %v", v, got)
		}
	}
}

func TestFilterTickets_All(t *testing.T) {
	if got := ticketIDs(FilterTickets(filterSample(), "all", "")); len(got) != 5 {
		t.Errorf("all = %v", got)
	}
}

func TestFilterTickets_OneStatus(t *testing.T) {
	if got := ticketIDs(FilterTickets(filterSample(), "deploye", "")); !reflect.DeepEqual(got, []string{"a", "d"}) {
		t.Errorf("deploye = %v", got)
	}
	if got := ticketIDs(FilterTickets(filterSample(), "echec", "")); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("echec = %v", got)
	}
	if got := FilterTickets(filterSample(), "analyse", ""); len(got) != 0 {
		t.Errorf("analyse = %v", got)
	}
}

func TestBuildTicketFilters(t *testing.T) {
	got := BuildTicketFilters(filterSample(), "", "")
	want := []TicketFilter{
		{Value: "", Label: "Non déployés", Count: 3, Active: true, Href: "/tickets"},
		{Value: "all", Label: "Tous", Count: 5, Href: "/tickets?status=all"},
		{Value: "brouillon", Label: tickets.Draft.Label(), Count: 1, Href: "/tickets?status=brouillon"},
		{Value: "deploye", Label: tickets.Deployed.Label(), Count: 2, Href: "/tickets?status=deploye"},
		{Value: "echec", Label: tickets.Failed.Label(), Count: 1, Href: "/tickets?status=echec"},
		{Value: "annule", Label: tickets.Cancelled.Label(), Count: 1, Href: "/tickets?status=annule"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filters =\n%+v\nwant\n%+v", got, want)
	}

	got = BuildTicketFilters(filterSample(), "analyse", "")
	if got[0].Active {
		t.Error("default chip active while filtering on analyse")
	}
	found := false
	for _, f := range got {
		if f.Value == "analyse" {
			found = true
			if f.Count != 0 || !f.Active {
				t.Errorf("analyse chip = %+v", f)
			}
		}
	}
	if !found {
		t.Error("requested status has no chip")
	}

	if got := BuildTicketFilters(filterSample(), "xyz", ""); !got[0].Active {
		t.Error("unknown value should activate the default chip")
	}
}

func TestTicketFilterURL(t *testing.T) {
	for _, c := range []struct{ status, kind, want string }{
		{"", "", "/tickets"},
		{"deploye", "", "/tickets?status=deploye"},
		{"echec", "", "/tickets?status=echec"},
		{"", "bug", "/tickets?kind=bug"},
		{"all", "securite", "/tickets?kind=securite&status=all"},
	} {
		if got := ticketFilterURL(c.status, c.kind); got != c.want {
			t.Errorf("ticketFilterURL(%q, %q) = %q, want %q", c.status, c.kind, got, c.want)
		}
	}
}

// Ticket « Type de ticket ».
func kindSample() []tickets.Ticket {
	return []tickets.Ticket{
		{ID: "a", Status: tickets.Draft, Kind: tickets.KindBug},
		{ID: "b", Status: tickets.Deployed, Kind: tickets.KindBug},
		{ID: "c", Status: tickets.Draft, Title: "Audit 01 — x"},
		{ID: "d", Status: tickets.Failed},
	}
}

func TestFilterTickets_ByKind(t *testing.T) {
	for _, c := range []struct {
		status, kind string
		want         []string
	}{
		{"", "bug", []string{"a"}},
		{"all", "bug", []string{"a", "b"}},
		{"all", "audit", []string{"c"}},
		{"all", "none", []string{"d"}},
		{"all", "xyz", []string{"a", "b", "c", "d"}},
	} {
		if got := ticketIDs(FilterTickets(kindSample(), c.status, c.kind)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("FilterTickets(%q, %q) = %v, want %v", c.status, c.kind, got, c.want)
		}
	}
}

func TestBuildTicketKindFilters(t *testing.T) {
	got := BuildTicketKindFilters(kindSample(), "", "")
	want := []TicketFilter{
		{Value: "", Label: "Tous types", Count: 3, Active: true, Href: "/tickets"},
		{Value: "bug", Label: "Bug", Count: 1, Href: "/tickets?kind=bug"},
		{Value: "audit", Label: "Audit", Count: 1, Href: "/tickets?kind=audit"},
		{Value: "none", Label: "Non classé", Count: 1, Href: "/tickets?kind=none"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kind filters =\n%+v\nwant\n%+v", got, want)
	}

	got = BuildTicketKindFilters(kindSample(), "all", "ergonomie")
	found := false
	for _, f := range got {
		if f.Value == "ergonomie" {
			found = true
			if f.Count != 0 || !f.Active || f.Href != "/tickets?kind=ergonomie&status=all" {
				t.Errorf("ergonomie chip = %+v", f)
			}
		}
	}
	if !found || got[0].Active {
		t.Errorf("requested kind: %+v", got)
	}
}

func TestBuildTicketFilters_CountsWithinKind(t *testing.T) {
	got := BuildTicketFilters(kindSample(), "", "bug")
	if got[0].Count != 1 || got[1].Count != 2 {
		t.Errorf("non déployés %d, tous %d, want 1 and 2", got[0].Count, got[1].Count)
	}
	if got[1].Href != "/tickets?kind=bug&status=all" {
		t.Errorf("status chip keeps the kind: %q", got[1].Href)
	}
}

func TestTicketKindChipClass(t *testing.T) {
	if got := ticketKindChipClass(tickets.KindBug); got != "chip chip-kind-bug" {
		t.Errorf("bug = %q", got)
	}
	if got := ticketKindChipClass(""); got != "chip" {
		t.Errorf("empty = %q", got)
	}
}
