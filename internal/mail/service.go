package mail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/JulianAndrieux/Jarvis/internal/changes"
	"github.com/JulianAndrieux/Jarvis/internal/tenancy"

	"github.com/JulianAndrieux/Jarvis/internal/secretbox"
)

// Service relève la boîte à intervalle régulier et fait trier les
// nouveaux emails par le modèle local, et porte la configuration de la
// boîte. Relève et tri sont deux boucles séparées : le tri attend son tour
// dans la file des modèles (un ticket peut la tenir une heure), la relève
// jamais.
type Service struct {
	Store   Store
	Syncer  *Syncer
	Triager *Triager // nil : pas de tri
	// Payments : l'analyse des paiements, après le tri, dans la même file
	// des modèles. nil : pas d'analyse.
	Payments *PaymentAnalyzer
	// Acquire : la file d'accès aux modèles (profil documents) — le tri
	// ne passe jamais pendant un autre traitement. nil : sans file.
	Acquire func(ctx context.Context) (func(), error)
	// ConfigPath : la configuration de la boîte ("" : jamais configurée).
	ConfigPath string
	// ConnectDrafts ouvre la connexion qui dépose un brouillon de réponse
	// (PrepareReply) — la seule écriture de Jarvis dans la boîte, sur une
	// connexion à part de la relève ; rien n'est jamais envoyé. nil :
	// brouillons désactivés.
	ConnectDrafts func(ctx context.Context, cfg Config) (DraftSession, error)
	// Interval : entre deux relèves (0 : 5 min).
	Interval time.Duration
	// TriageBatch : emails triés d'affilée au plus (0 : 20), avant de
	// rendre la main et de reprendre aussitôt.
	TriageBatch int
	// Stager met en attente l'archivage et la marque « payé » faits par
	// l'assistant en mode validation (audit SEC-12) ; mail.Applier les
	// applique au commit. nil : sans changeset (le mode validation est
	// alors indisponible).
	Stager *changes.Stager
	Now    func() time.Time
	Log    func(format string, args ...any)

	mu         sync.Mutex
	status     Status
	syncErr    string
	triageErr  string
	payErr     string
	kick       chan struct{}
	triageKick chan struct{} // DefaultScope : portée du travail de fond (relève, tri) quand le
	// contexte n'en porte pas.
	DefaultScope tenancy.Scope // Key chiffre le mot de passe de la boîte au repos (jalon 50). Sans
	// elle, Configure refuse d'écrire plutôt que de reposer un mot de passe
	// en clair.
	Key secretbox.Key
}

// DB rend la persistance des emails vue depuis la portée de l'appel — les
// handlers passent par ici, jamais par Store directement.
func (s *Service) DB(ctx context.Context) Store {
	return scopedStore(ctx, s.Store, s.DefaultScope)
}

// Status : l'état de la relève, affiché dans l'interface.
type Status struct {
	Configured bool
	Account    string
	Running    bool
	LastSync   time.Time // dernière relève réussie
	LastNew    int       // nouveaux emails à la dernière relève
	LastError  string    // dernière erreur (relève ou tri), "" si le dernier cycle a réussi
}

// errBadReply : le modèle a répondu, mais inutilisable — noté sur l'email.
var errBadReply = errors.New("réponse du modèle inutilisable")

// Config : la configuration enregistrée.
func (s *Service) Config() (Config, bool, error) {
	if s.ConfigPath == "" {
		return Config{}, false, nil
	}
	return LoadConfigKey(s.ConfigPath, s.Key)
}

// Configure vérifie la connexion avec cette configuration, puis
// l'enregistre et lance une relève. Refusée par le serveur : rien n'est
// enregistré.
func (s *Service) Configure(ctx context.Context, c Config) error {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	if s.ConfigPath == "" {
		return errors.New("aucun emplacement pour la configuration de la boîte")
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	sess, err := s.Syncer.Connect(tctx, c)
	if err != nil {
		return err
	}
	sess.Logout()
	if err := SaveConfigKey(s.ConfigPath, c, s.Key); err != nil {
		return err
	}
	s.logf("mail: boîte configurée (%s)", c)
	s.Kick()
	return nil
}

// Status : l'état courant.
func (s *Service) Status() Status {
	c, ok, _ := s.Config()
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Configured, st.Account = ok, c.User
	var errs []string
	if s.syncErr != "" {
		errs = append(errs, "Relève : "+s.syncErr)
	}
	if s.triageErr != "" {
		errs = append(errs, "Tri : "+s.triageErr)
	}
	if s.payErr != "" {
		errs = append(errs, "Paiements : "+s.payErr)
	}
	st.LastError = strings.Join(errs, " — ")
	return st
}

// Kick demande une relève sans attendre l'intervalle.
func (s *Service) Kick() { signal(s.channels()) }

func (s *Service) kickTriage() {
	_, t := s.channelsBoth()
	signal(t)
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default: // déjà demandé
	}
}

func (s *Service) channels() chan struct{} {
	k, _ := s.channelsBoth()
	return k
}

func (s *Service) channelsBoth() (kick, triage chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.kick == nil {
		s.kick, s.triageKick = make(chan struct{}, 1), make(chan struct{}, 1)
	}
	return s.kick, s.triageKick
}

// Retriage efface le tri d'un email et son analyse des paiements, et les
// fait refaire (la marque « payé » de l'utilisateur reste).
func (s *Service) Retriage(ctx context.Context, id string) error {
	if err := s.DB(ctx).SetTriage(ctx, id, Triage{}); err != nil {
		return err
	}
	if err := s.DB(ctx).SetPayment(ctx, id, Payment{}); err != nil {
		return err
	}
	s.kickTriage()
	return nil
}

// ErrHoldNeedsChangeset : une action à valider sans changeset pour
// l'attendre — refusée plutôt qu'écrite en silence.
var ErrHoldNeedsChangeset = errors.New("mail: validation impossible sans changeset")

// stage met en attente field (archived, paid) passant à true si l'origine
// du contexte est une action à valider (mode validation de l'assistant).
// held : l'appelant ne doit pas écrire. Sans origine à valider (interface,
// mode « tout de suite »), rien n'est mis en attente.
func (s *Service) stage(ctx context.Context, id, field string) (held bool, err error) {
	if org, ok := changes.OriginFrom(ctx); !ok || !org.Hold {
		return false, nil
	}
	if s.Stager == nil {
		return true, ErrHoldNeedsChangeset
	}
	m, ok, err := s.DB(ctx).Get(ctx, id)
	if err != nil {
		return true, err
	}
	if !ok {
		return true, fmt.Errorf("mail: email %s introuvable", id)
	}
	return true, s.Stager.Stage(ctx, changes.Op{Kind: changes.KindEmail, Target: id, Label: m.Subject,
		Field: field, Action: changes.Set, Before: changes.JSON(false), After: changes.JSON(true)})
}

// MarkPaid : l'utilisateur a payé (rien n'est payé par Jarvis). Une action
// de l'assistant en mode validation est mise en attente.
func (s *Service) MarkPaid(ctx context.Context, id string) error {
	if held, err := s.stage(ctx, id, fieldPaid); held {
		return err
	}
	return s.DB(ctx).SetPaid(ctx, id, true, s.now())
}

// MarkUnpaid défait MarkPaid.
func (s *Service) MarkUnpaid(ctx context.Context, id string) error {
	return s.DB(ctx).SetPaid(ctx, id, false, time.Time{})
}

// Archive range un email dans Jarvis (la boîte n'est pas modifiée). Une
// action de l'assistant en mode validation est mise en attente.
func (s *Service) Archive(ctx context.Context, id string) error {
	if held, err := s.stage(ctx, id, fieldArchived); held {
		return err
	}
	return s.DB(ctx).SetArchived(ctx, id, true, s.now())
}

// Unarchive le remet dans les listes.
func (s *Service) Unarchive(ctx context.Context, id string) error {
	return s.DB(ctx).SetArchived(ctx, id, false, time.Time{})
}

// ArchiveNoReply archive les emails triés sans réponse attendue et rend
// leur nombre ; ceux que le modèle n'a pas encore lus restent.
func (s *Service) ArchiveNoReply(ctx context.Context) (int, error) {
	return s.DB(ctx).ArchiveMatching(ctx, Query{NoReply: true}, s.now())
}

// Run relève tout de suite, puis à chaque intervalle ou demande ; le tri
// tourne à côté, relancé après chaque relève. Jusqu'à l'arrêt de ctx ; Run
// ne rend la main qu'une fois le tri en cours terminé (arrêt propre,
// audit QUA-03).
func (s *Service) Run(ctx context.Context) {
	interval := s.interval()
	kick, triage := s.channelsBoth()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			if more := s.triageOnce(ctx); more && ctx.Err() == nil {
				continue // d'autres attendent : sans attendre l'intervalle
			}
			select {
			case <-ctx.Done():
				return
			case <-triage:
			case <-time.After(interval):
			}
		}
	}()
	for {
		s.syncOnce(ctx)
		s.kickTriage()
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		case <-kick:
		}
	}
}

// Cycle : une relève puis un lot de tri, l'un après l'autre (tests).
func (s *Service) Cycle(ctx context.Context) {
	s.syncOnce(ctx)
	s.triageOnce(ctx)
}

func (s *Service) interval() time.Duration {
	if s.Interval <= 0 {
		return 5 * time.Minute
	}
	return s.Interval
}

// syncOnce relève la boîte, si elle est configurée.
func (s *Service) syncOnce(ctx context.Context) {
	cfg, ok, err := s.Config()
	if err != nil || !ok {
		s.setSyncErr(err)
		return
	}
	s.setRunning(true)
	defer s.setRunning(false)
	sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	rep, err := s.Syncer.Sync(sctx, cfg)
	cancel()
	s.setSyncErr(err)
	if err != nil {
		s.logf("mail: relève : %v", err)
		return
	}
	s.mu.Lock()
	s.status.LastSync, s.status.LastNew = s.now(), rep.New
	s.mu.Unlock()
	if rep.New > 0 {
		s.logf("mail: %d nouveaux emails", rep.New)
	}
}

// triageOnce trie un lot, puis analyse un lot de paiements ; more : d'autres
// attendent encore.
func (s *Service) triageOnce(ctx context.Context) bool {
	more, err := s.triagePending(ctx)
	s.mu.Lock()
	s.triageErr = ""
	if err != nil {
		s.triageErr = strings.TrimPrefix(err.Error(), "mail: tri : ")
	}
	s.mu.Unlock()
	if err != nil {
		s.logf("mail: tri : %v", err)
		return false
	}
	morePay, err := s.analyzePayments(ctx)
	s.mu.Lock()
	s.payErr = ""
	if err != nil {
		s.payErr = strings.TrimPrefix(err.Error(), "mail: paiement : ")
	}
	s.mu.Unlock()
	if err != nil {
		s.logf("mail: paiement : %v", err)
		return false
	}
	return more || morePay
}

// analyzePayments analyse les candidats en attente (un lot au plus : more
// si d'autres attendent). Une réponse inutilisable est notée sur l'email ;
// un modèle indisponible arrête l'analyse (retentée au cycle suivant).
func (s *Service) analyzePayments(ctx context.Context) (more bool, err error) {
	if s.Payments == nil {
		return false, nil
	}
	batch := s.TriageBatch
	if batch <= 0 {
		batch = 20
	}
	db := s.DB(ctx)
	pending, err := db.List(ctx, Query{PaymentPending: true, Archive: ArchiveAny, Limit: batch})
	if err != nil {
		return false, err
	}
	for _, m := range pending {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		release := func() {}
		if s.Acquire != nil {
			if release, err = s.Acquire(ctx); err != nil {
				return false, err
			}
		}
		p, err := s.Payments.Analyze(ctx, db, m)
		release()
		if errors.Is(err, errBadReply) {
			p = Payment{Error: err.Error(), Model: s.Payments.Model, At: s.now(), Version: PaymentVersion}
		} else if err != nil {
			return false, err
		}
		if err := db.SetPayment(ctx, m.ID, p); err != nil {
			return false, err
		}
	}
	return len(pending) == batch, nil
}

func (s *Service) setSyncErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncErr = ""
	if err != nil {
		s.syncErr = err.Error()
	}
}

// triagePending trie les emails en attente (un lot au plus : more si
// d'autres attendent encore). Une réponse inutilisable est notée sur
// l'email ; un modèle indisponible arrête le tri (retenté au cycle
// suivant).
func (s *Service) triagePending(ctx context.Context) (more bool, err error) {
	if s.Triager == nil {
		return false, nil
	}
	batch := s.TriageBatch
	if batch <= 0 {
		batch = 20
	}
	pending, err := s.DB(ctx).List(ctx, Query{Untriaged: true, Archive: ArchiveAny, Limit: batch})
	if err != nil {
		return false, err
	}
	for _, m := range pending {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		release := func() {}
		if s.Acquire != nil {
			if release, err = s.Acquire(ctx); err != nil {
				return false, err
			}
		}
		t, err := s.Triager.Triage(ctx, m)
		release()
		if errors.Is(err, errBadReply) {
			t = Triage{Error: err.Error(), Model: s.Triager.Model, At: s.now(), Version: TriageVersion}
		} else if err != nil {
			return false, err
		}
		if err := s.DB(ctx).SetTriage(ctx, m.ID, t); err != nil {
			return false, err
		}
	}
	return len(pending) == batch, nil
}

func (s *Service) setRunning(v bool) {
	s.mu.Lock()
	s.status.Running = v
	s.mu.Unlock()
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}
