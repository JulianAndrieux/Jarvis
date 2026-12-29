package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
)

const (
	// DefaultInterval : rafraîchissement des agendas.
	DefaultInterval = 15 * time.Minute
	// DefaultMaxBytes : taille maximale d'un agenda téléchargé. Au-delà,
	// c'est une erreur affichée, jamais une troncature silencieuse.
	DefaultMaxBytes = 10 << 20
	// WindowBefore, WindowAfter : la fenêtre développée autour de
	// maintenant.
	WindowBefore = 7 * 24 * time.Hour
	WindowAfter  = 60 * 24 * time.Hour
	fetchTimeout = 30 * time.Second
	userAgent    = "Jarvis-calendar/1.0"
)

// Service lit les agendas configurés, les rafraîchit à intervalle régulier
// et garde leurs événements en mémoire — jamais en base ni sur disque. Un
// agenda en erreur garde ses derniers événements connus.
//
// ConfigPath vide : aucun agenda, aucune requête.
type Service struct {
	ConfigPath string
	Key        secretbox.Key
	// Client : nil = client par défaut (délai de 30 s).
	Client   *http.Client
	Interval time.Duration
	Now      func() time.Time
	Log      func(format string, a ...any)
	// Location : fuseau des heures flottantes et des fuseaux inconnus (nil :
	// time.Local).
	Location *time.Location
	// MaxBytes : 0 = DefaultMaxBytes.
	MaxBytes int64

	mu     sync.RWMutex
	loaded bool
	cfg    Config
	loadEr string
	state  map[string]*sourceState // par adresse

	kickOnce sync.Once
	kick     chan struct{}
}

type sourceState struct {
	events      []Event
	lastOK      time.Time
	err         string
	skipped     int
	unsupported int
}

// Status : l'état des agendas, pour l'interface (jamais l'adresse).
type Status struct {
	Configured bool
	// Error : configuration illisible.
	Error   string
	Sources []SourceStatus
}

// SourceStatus : l'état d'un agenda.
type SourceStatus struct {
	Name string
	// Masked : l'adresse réduite à son serveur.
	Masked string
	LastOK time.Time
	Error  string
	Events int
	// Skipped : événements illisibles ignorés ; Unsupported : récurrences
	// non prises en charge (première occurrence seule).
	Skipped     int
	Unsupported int
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) loc() *time.Location {
	if s.Location != nil {
		return s.Location
	}
	return time.Local
}

func (s *Service) logf(format string, a ...any) {
	if s.Log != nil {
		s.Log(format, a...)
	}
}

func (s *Service) kicker() chan struct{} {
	s.kickOnce.Do(func() { s.kick = make(chan struct{}, 1) })
	return s.kick
}

// Kick demande un rafraîchissement sans attendre l'intervalle.
func (s *Service) Kick() {
	select {
	case s.kicker() <- struct{}{}:
	default:
	}
}

// ensureLoaded lit la configuration une fois (sous verrou d'écriture).
func (s *Service) ensureLoaded() {
	if s.loaded {
		return
	}
	s.loaded = true
	if s.ConfigPath == "" {
		return
	}
	c, _, err := LoadConfigKey(s.ConfigPath, s.Key)
	if err != nil {
		s.loadEr = err.Error()
		s.logf("agenda : %v", err)
		return
	}
	s.cfg = c
}

func (s *Service) sources() []Source {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded()
	return append([]Source(nil), s.cfg.Sources...)
}

// Configured : au moins un agenda configuré.
func (s *Service) Configured() bool { return len(s.sources()) > 0 }

// AddSource ajoute un agenda (adresse https seulement), enregistre la
// configuration chiffrée et déclenche une lecture.
func (s *Service) AddSource(ctx context.Context, name, rawURL string) error {
	if s.ConfigPath == "" {
		return errors.New("agenda désactivé (--calendar-config vide)")
	}
	rawURL = strings.TrimSpace(rawURL)
	if err := ValidateURL(rawURL); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Agenda"
	}
	s.mu.Lock()
	s.ensureLoaded()
	if s.loadEr != "" {
		s.mu.Unlock()
		return fmt.Errorf("configuration illisible, rien n'est écrit : %s", s.loadEr)
	}
	next := Config{Sources: append(append([]Source(nil), s.cfg.Sources...), Source{Name: name, URL: rawURL})}
	if err := SaveConfigKey(s.ConfigPath, next, s.Key); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cfg = next
	s.mu.Unlock()
	s.Kick()
	return nil
}

// RemoveSource retire l'agenda de rang i (celui de Status().Sources) et
// oublie ses événements.
func (s *Service) RemoveSource(ctx context.Context, i int) error {
	if s.ConfigPath == "" {
		return errors.New("agenda désactivé (--calendar-config vide)")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded()
	if s.loadEr != "" {
		return fmt.Errorf("configuration illisible, rien n'est écrit : %s", s.loadEr)
	}
	if i < 0 || i >= len(s.cfg.Sources) {
		return fmt.Errorf("agenda %d introuvable", i)
	}
	next := Config{Sources: append(append([]Source(nil), s.cfg.Sources[:i]...), s.cfg.Sources[i+1:]...)}
	if err := SaveConfigKey(s.ConfigPath, next, s.Key); err != nil {
		return err
	}
	delete(s.state, s.cfg.Sources[i].URL)
	s.cfg = next
	return nil
}

// Run rafraîchit tout de suite, puis à chaque intervalle et à chaque
// Kick, jusqu'à l'annulation de ctx. Sans configuration : rien.
func (s *Service) Run(ctx context.Context) {
	if s.ConfigPath == "" {
		return
	}
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kicker():
		}
	}
}

// Refresh lit chaque agenda configuré et remplace ses événements en
// mémoire ; un agenda en erreur garde les précédents.
func (s *Service) Refresh(ctx context.Context) {
	if s.ConfigPath == "" {
		return
	}
	now := s.now()
	from, to := now.Add(-WindowBefore), now.Add(WindowAfter)
	for _, src := range s.sources() {
		if ctx.Err() != nil {
			return
		}
		evs, skipped, unsupported, err := s.read(ctx, src, from, to)
		s.mu.Lock()
		if s.state == nil {
			s.state = map[string]*sourceState{}
		}
		if !s.stillConfigured(src.URL) {
			s.mu.Unlock()
			continue
		}
		st := s.state[src.URL]
		if st == nil {
			st = &sourceState{}
			s.state[src.URL] = st
		}
		if err != nil {
			st.err = err.Error()
			s.mu.Unlock()
			s.logf("agenda %s : %v", src.Name, err)
			continue
		}
		st.events, st.lastOK, st.err, st.skipped, st.unsupported = evs, now, "", skipped, unsupported
		s.mu.Unlock()
	}
}

func (s *Service) stillConfigured(u string) bool {
	for _, src := range s.cfg.Sources {
		if src.URL == u {
			return true
		}
	}
	return false
}

func (s *Service) read(ctx context.Context, src Source, from, to time.Time) ([]Event, int, int, error) {
	data, err := s.fetch(ctx, src.URL)
	if err != nil {
		return nil, 0, 0, err
	}
	vevs, skipped, err := Parse(data, s.loc())
	if err != nil {
		return nil, 0, 0, err
	}
	unsupported := 0
	for _, v := range vevs {
		if v.Unsupported != "" {
			unsupported++
		}
	}
	return Expand(vevs, src.Name, from, to), skipped, unsupported, nil
}

// fetch télécharge un agenda. L'adresse porte le secret : aucune erreur
// rendue ne la contient (un *url.Error la cite en entier).
func (s *Service) fetch(ctx context.Context, rawURL string) ([]byte, error) {
	masked := MaskURL(rawURL)
	clean := func(err error) error {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		msg := err.Error()
		if u, perr := url.Parse(rawURL); perr == nil {
			for _, secret := range []string{rawURL, u.Path, u.EscapedPath(), u.RawQuery} {
				if secret != "" && secret != "/" {
					msg = strings.ReplaceAll(msg, secret, "…")
				}
			}
		}
		return fmt.Errorf("%s : %s", masked, msg)
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, clean(err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/calendar, */*;q=0.5")
	client := &http.Client{Timeout: fetchTimeout}
	if s.Client != nil {
		c := *s.Client
		client = &c
	}
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if !strings.EqualFold(r.URL.Scheme, "https") {
			return errors.New("redirection hors https refusée")
		}
		if len(via) >= 5 {
			return errors.New("trop de redirections")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, clean(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s : HTTP %d", masked, resp.StatusCode)
	}
	max := s.MaxBytes
	if max <= 0 {
		max = DefaultMaxBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, clean(err)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%s : agenda trop volumineux (plus de %d Mo)", masked, max>>20)
	}
	return data, nil
}

// Between : les événements connus qui chevauchent [from, to), triés — une
// copie, indépendante de la mémoire du service.
func (s *Service) Between(from, to time.Time) []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Event
	for _, src := range s.cfg.Sources {
		st := s.state[src.URL]
		if st == nil {
			continue
		}
		for _, e := range st.events {
			if e.Start.Before(to) && (e.End.After(from) || !e.Start.Before(from) && !e.End.After(e.Start)) {
				out = append(out, e)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// Status : l'état de chaque agenda, sans adresse.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded()
	st := Status{Configured: len(s.cfg.Sources) > 0, Error: s.loadEr}
	for _, src := range s.cfg.Sources {
		ss := SourceStatus{Name: src.Name, Masked: MaskURL(src.URL)}
		if x := s.state[src.URL]; x != nil {
			ss.LastOK, ss.Error, ss.Events, ss.Skipped, ss.Unsupported = x.lastOK, x.err, len(x.events), x.skipped, x.unsupported
		}
		st.Sources = append(st.Sources, ss)
	}
	return st
}
