package mail

import (
	"context"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/JulianAndrieux/Jarvis/internal/imap"
)

func TestSync_ReadsReferences(t *testing.T) {
	raw := []byte("From: Alice <alice@example.com>\r\nSubject: Re: x\r\nMessage-ID: <c@x>\r\n" +
		"References: <a@x>\r\n  <b@x>\r\n\r\nCorps\r\n")
	sess := &fakeSession{validity: 7, msgs: map[uint32]imap.Message{
		20: {UID: 20, InternalDate: now.AddDate(0, 0, -1), Raw: raw},
	}}
	store := NewFakeStore()
	if _, err := newSyncer(store, sess).Sync(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	ms, _ := store.List(context.Background(), Query{})
	if len(ms) != 1 || ms[0].References != "<a@x> <b@x>" || ms[0].MessageID != "<c@x>" {
		t.Fatalf("stored = %+v", ms)
	}
}

// Garde : la relève n'écrit jamais dans la boîte — EXAMINE, recherches,
// FETCH (BODY.PEEK) et LOGOUT seulement.
func TestSync_StaysReadOnly(t *testing.T) {
	sess := &fakeSession{validity: 7, msgs: map[uint32]imap.Message{
		20: {UID: 20, InternalDate: now.AddDate(0, 0, -1), Raw: rawMail("A", "<a@x>", "a")},
		21: {UID: 21, InternalDate: now.AddDate(0, 0, -1), Raw: rawMail("B", "<b@x>", "b")},
		22: {UID: 22, InternalDate: now.AddDate(0, 0, -1), Raw: rawMail("C", "<c@x>", "c")},
	}}
	store := NewFakeStore()
	for i := 0; i < 2; i++ { // première relève, puis relève suivante
		if _, err := newSyncer(store, sess).Sync(context.Background(), cfg); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range sess.calls {
		verb, _, _ := strings.Cut(c, " ")
		switch verb {
		case "EXAMINE", "SINCE", "AFTER", "FETCH", "LOGOUT":
		default:
			t.Errorf("sync issued %q: the mailbox must stay read-only", c)
		}
		if c == "EXAMINE INBOX" {
			continue
		}
		if verb == "EXAMINE" {
			t.Errorf("sync opened %q", c)
		}
	}
}

// Garde : l'interface de la relève n'a aucune méthode d'écriture. Une
// écriture (le brouillon de réponse) passe par DraftSession, sur une
// connexion à part.
func TestSession_HasNoWriteMethod(t *testing.T) {
	typ := reflect.TypeOf((*Session)(nil)).Elem()
	var got []string
	for i := 0; i < typ.NumMethod(); i++ {
		got = append(got, typ.Method(i).Name)
	}
	sort.Strings(got)
	want := "Examine,Fetch,Logout,SearchAfter,SearchSince"
	if strings.Join(got, ",") != want {
		t.Errorf("Session methods = %v, want exactly %s — a write belongs to DraftSession (separate connection), never to the sync session", got, want)
	}
}

// Garde : Jarvis n'envoie jamais d'email — aucun paquet du module
// n'importe SMTP, et go.mod n'en dépend pas.
func TestNoSMTPAnywhere(t *testing.T) {
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(gomod)), "smtp") {
		t.Error("go.mod mentions smtp: Jarvis must never send email")
	}
	fset := token.NewFileSet()
	files := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "node_modules" || name == "bin" || name == "dist" || name == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		files++
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(strings.ToLower(p), "smtp") {
				rel, _ := filepath.Rel(root, path)
				t.Errorf("%s imports %q: Jarvis must never send email (drafts only)", rel, p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 50 {
		t.Errorf("only %d Go files scanned: the walk did not cover the module", files)
	}
}

// Garde : le client IMAP ne sait ni envoyer, ni modifier des flags.
func TestImapClientCannotSend(t *testing.T) {
	typ := reflect.TypeOf(&imap.Client{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		for _, bad := range []string{"Send", "Smtp", "SMTP", "Store"} {
			if strings.Contains(name, bad) {
				t.Errorf("imap.Client.%s: Jarvis must never send email nor change flags", name)
			}
		}
	}
}

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}
