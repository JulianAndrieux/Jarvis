package publicurl

import (
	"strings"
	"testing"
)

func TestParse_EmptyIsDisabled(t *testing.T) {
	u, err := Parse("")
	if err != nil {
		t.Fatalf("Parse(\"\") : %v", err)
	}
	if u.Enabled() {
		t.Error("une adresse vide doit laisser l'option désactivée")
	}
	u, err = Parse("   ")
	if err != nil || u.Enabled() {
		t.Errorf("des espaces seuls valent vide : %+v, %v", u, err)
	}
}

func TestParse_AcceptsHTTPSHost(t *testing.T) {
	cases := []struct{ raw, origin, host string }{
		{"https://jarvis.tail1234.ts.net", "https://jarvis.tail1234.ts.net", "jarvis.tail1234.ts.net"},
		{"https://jarvis.tail1234.ts.net/", "https://jarvis.tail1234.ts.net", "jarvis.tail1234.ts.net"},
		{"https://jarvis.tail1234.ts.net:8443", "https://jarvis.tail1234.ts.net:8443", "jarvis.tail1234.ts.net:8443"},
		{"HTTPS://Jarvis.Tail1234.ts.net", "https://jarvis.tail1234.ts.net", "jarvis.tail1234.ts.net"},
	}
	for _, c := range cases {
		u, err := Parse(c.raw)
		if err != nil {
			t.Fatalf("Parse(%q) : %v", c.raw, err)
		}
		if !u.Enabled() || u.Origin != c.origin || u.Host != c.host {
			t.Errorf("Parse(%q) = %+v, veut origine %q hôte %q", c.raw, u, c.origin, c.host)
		}
	}
}

func TestParse_Rejects(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"http://jarvis.ts.net", "https"},
		{"https://jarvis.ts.net/app", "chemin"},
		{"https://jarvis.ts.net/?x=1", "requête"},
		{"https://jarvis.ts.net/#frag", "fragment"},
		{"https://user@jarvis.ts.net", "identifiants"},
		{"https://", "hôte"},
		{"javascript:alert(1)", "https"},
		{"jarvis.ts.net", "https"},
	}
	for _, c := range cases {
		_, err := Parse(c.raw)
		if err == nil {
			t.Errorf("Parse(%q) doit échouer", c.raw)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%q) : %v, doit mentionner %q", c.raw, err, c.want)
		}
	}
}

func TestMatches_CaseInsensitive(t *testing.T) {
	u, err := Parse("https://jarvis.tail1234.ts.net")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Matches("JARVIS.tail1234.ts.net") {
		t.Error("la comparaison d'hôte doit ignorer la casse")
	}
	if u.Matches("127.0.0.1:8090") {
		t.Error("l'adresse locale n'est pas l'adresse publique")
	}
	if (URL{}).Matches("") || (URL{}).Matches("jarvis.tail1234.ts.net") {
		t.Error("une adresse désactivée ne correspond à rien")
	}
}

func TestCallback(t *testing.T) {
	u, _ := Parse("https://jarvis.tail1234.ts.net/")
	if got := u.Callback(); got != "https://jarvis.tail1234.ts.net/auth/callback" {
		t.Errorf("Callback = %q", got)
	}
	if (URL{}).Callback() != "" {
		t.Error("désactivée : pas d'adresse de retour")
	}
}
