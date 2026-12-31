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
		if got := ticketIDs(FilterTickets(filterSample(), v)); !reflect.DeepEqual(got, []string{"b", "c", "e"}) {
			t.Errorf("FilterTickets(%q) = %v", v, got)
		}
	}
}

func TestFilterTickets_All(t *testing.T) {
	if got := ticketIDs(FilterTickets(filterSample(), "all")); len(got) != 5 {
		t.Errorf("all = %v", got)
	}
}

func TestFilterTickets_OneStatus(t *testing.T) {
	if got := ticketIDs(FilterTickets(filterSample(), "deploye")); !reflect.DeepEqual(got, []string{"a", "d"}) {
		t.Errorf("deploye = %v", got)
	}
	if got := ticketIDs(FilterTickets(filterSample(), "echec")); !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("echec = %v", got)
	}
	if got := FilterTickets(filterSample(), "analyse"); len(got) != 0 {
		t.Errorf("analyse = %v", got)
	}
}

func TestBuildTicketFilters(t *testing.T) {
	got := BuildTicketFilters(filterSample(), "")
	want := []TicketFilter{
		{Value: "", Label: "Non déployés", Count: 3, Active: true},
		{Value: "all", Label: "Tous", Count: 5},
		{Value: "brouillon", Label: tickets.Draft.Label(), Count: 1},
		{Value: "deploye", Label: tickets.Deployed.Label(), Count: 2},
		{Value: "echec", Label: tickets.Failed.Label(), Count: 1},
		{Value: "annule", Label: tickets.Cancelled.Label(), Count: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filters =\n%+v\nwant\n%+v", got, want)
	}

	got = BuildTicketFilters(filterSample(), "analyse")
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

	if got := BuildTicketFilters(filterSample(), "xyz"); !got[0].Active {
		t.Error("unknown value should activate the default chip")
	}
}

func TestTicketFilterURL(t *testing.T) {
	if got := ticketFilterURL(""); got != "/tickets" {
		t.Errorf("default URL = %q", got)
	}
	if got := ticketFilterURL("deploye"); got != "/tickets?status=deploye" {
		t.Errorf("deploye URL = %q", got)
	}
}
