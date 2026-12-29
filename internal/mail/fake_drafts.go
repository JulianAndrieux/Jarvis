package mail

import (
	"context"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/imap"
)

// AppendCall : un brouillon reçu par FakeDrafts.
type AppendCall struct {
	Mailbox string
	Flags   []string
	Date    time.Time
	Msg     []byte
}

// FakeDrafts : un dossier Brouillons en mémoire, pour les tests (de ce
// paquet et des autres). Sa méthode Connect tient lieu de
// Service.ConnectDrafts. Sûr pour un usage concurrent.
type FakeDrafts struct {
	mu         sync.Mutex
	entries    []imap.ListEntry
	connectErr error
	appendErr  error
	calls      []string
	appended   []AppendCall
}

// NewFakeDrafts : une boîte à la Gmail (INBOX et « [Gmail]/Drafts »).
func NewFakeDrafts() *FakeDrafts {
	return &FakeDrafts{entries: []imap.ListEntry{
		{Name: "INBOX", Delimiter: "/", Attributes: []string{`\HasNoChildren`}},
		{Name: "[Gmail]/Drafts", Delimiter: "/", Attributes: []string{`\HasNoChildren`, `\Drafts`}},
	}}
}

// SetEntries remplace les boîtes rendues par LIST.
func (f *FakeDrafts) SetEntries(e []imap.ListEntry) { f.mu.Lock(); f.entries = e; f.mu.Unlock() }

// FailConnect / FailAppend : la connexion ou le dépôt échoue.
func (f *FakeDrafts) FailConnect(err error) { f.mu.Lock(); f.connectErr = err; f.mu.Unlock() }
func (f *FakeDrafts) FailAppend(err error)  { f.mu.Lock(); f.appendErr = err; f.mu.Unlock() }

// Calls : CONNECT, LIST, APPEND, LOGOUT, dans l'ordre.
func (f *FakeDrafts) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// Appended : les brouillons déposés (y compris ceux refusés par FailAppend).
func (f *FakeDrafts) Appended() []AppendCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]AppendCall(nil), f.appended...)
}

func (f *FakeDrafts) Connect(ctx context.Context, cfg Config) (DraftSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "CONNECT")
	if f.connectErr != nil {
		return nil, f.connectErr
	}
	return fakeDraftSession{f}, nil
}

type fakeDraftSession struct{ f *FakeDrafts }

func (s fakeDraftSession) List(ref, pattern string) ([]imap.ListEntry, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.calls = append(s.f.calls, "LIST")
	return append([]imap.ListEntry(nil), s.f.entries...), nil
}

func (s fakeDraftSession) Append(mailbox string, flags []string, date time.Time, msg []byte) error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.calls = append(s.f.calls, "APPEND")
	if s.f.appendErr != nil {
		return s.f.appendErr
	}
	s.f.appended = append(s.f.appended, AppendCall{Mailbox: mailbox, Flags: append([]string(nil), flags...), Date: date, Msg: append([]byte(nil), msg...)})
	return nil
}

func (s fakeDraftSession) Logout() error {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.calls = append(s.f.calls, "LOGOUT")
	return nil
}
