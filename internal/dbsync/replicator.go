package dbsync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ErrHistoryLost : le flux ne peut pas reprendre là où il s'était arrêté
// (l'oplog de la base locale ne remonte plus jusque-là).
var ErrHistoryLost = errors.New("dbsync: historique du flux perdu")

// MaxApplyAttempts : essais d'application d'un même événement avant une
// convergence complète (un conflit persistant ne bloque pas le flux).
const MaxApplyAttempts = 10

// Stream : un change stream ouvert.
type Stream interface {
	Next(ctx context.Context) bool
	Current() bson.Raw
	Err() error
	// ResumeToken : le jeton du dernier événement lu, ou le point de départ
	// du flux si aucun événement n'a encore été lu.
	ResumeToken() bson.Raw
	Close(ctx context.Context) error
}

// StreamOpener ouvre le flux des modifications de la base locale, après le
// jeton resume (nil : à partir de maintenant).
type StreamOpener interface {
	Open(ctx context.Context, resume bson.Raw) (Stream, error)
}

// MongoOpener : le change stream de toute une base (db.Watch), document
// complet relu à chaque update, collections non répliquées filtrées par le
// serveur (l'enregistrement de l'état ne produit donc aucun événement).
type MongoOpener struct {
	DB *mongo.Database
	// LocalOnly : collections qui restent dans la base locale.
	LocalOnly []string
}

func (o MongoOpener) Open(ctx context.Context, resume bson.Raw) (Stream, error) {
	opts := options.ChangeStream().SetFullDocument(options.UpdateLookup)
	if len(resume) > 0 {
		// startAfter accepte aussi le jeton d'un invalidate.
		opts.SetStartAfter(resume)
	}
	pipeline := mongo.Pipeline{{{Key: "$match", Value: bson.D{
		{Key: "ns.coll", Value: bson.D{{Key: "$not", Value: bson.Regex{Pattern: ExcludedPattern()}}}},
	}}}}
	if len(o.LocalOnly) > 0 {
		pipeline = append(pipeline, bson.D{{Key: "$match", Value: bson.D{{Key: "ns.coll", Value: bson.D{{Key: "$nin", Value: o.LocalOnly}}}}}})
	}
	cs, err := o.DB.Watch(ctx, pipeline, opts)
	if err != nil {
		return nil, err
	}
	return mongoStream{cs}, nil
}

type mongoStream struct{ cs *mongo.ChangeStream }

func (s mongoStream) Next(ctx context.Context) bool   { return s.cs.Next(ctx) }
func (s mongoStream) Current() bson.Raw               { return s.cs.Current }
func (s mongoStream) Err() error                      { return s.cs.Err() }
func (s mongoStream) ResumeToken() bson.Raw           { return s.cs.ResumeToken() }
func (s mongoStream) Close(ctx context.Context) error { return s.cs.Close(ctx) }

// CurrentToken : un jeton qui marque « maintenant » dans le flux de db —
// pris avant une convergence complète, il permet de reprendre ensuite sans
// rien perdre de ce qui s'est écrit pendant.
func CurrentToken(ctx context.Context, o StreamOpener) (bson.Raw, error) {
	s, err := o.Open(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer s.Close(context.Background())
	return append(bson.Raw(nil), s.ResumeToken()...), nil
}

// IsHistoryLost : l'erreur dit que le flux ne peut pas reprendre.
func IsHistoryLost(err error) bool {
	if errors.Is(err, ErrHistoryLost) {
		return true
	}
	var se mongo.ServerError
	if errors.As(err, &se) {
		// 286 ChangeStreamHistoryLost, 280 ChangeStreamFatalError.
		return se.HasErrorCode(286) || se.HasErrorCode(280)
	}
	return false
}

// DefaultBackoff : 1 s, 2 s, 4 s… plafonné à 5 min.
func DefaultBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 10 {
		return 5 * time.Minute
	}
	d := time.Second << (attempt - 1)
	if d > 5*time.Minute {
		return 5 * time.Minute
	}
	return d
}

// Status : l'état du réplicateur, pour l'Admin et la barre latérale.
type Status struct {
	Running       bool
	LastAppliedAt time.Time
	Applied       int64
	// LastError : la dernière erreur, effacée au premier succès qui suit.
	LastError      string
	LastErrorSince time.Time
	Resyncs        int
}

// Replicator applique sur la réplique (Atlas) chaque modification de la
// base locale, dans l'ordre, et enregistre son jeton après chaque
// événement : un arrêt net (redémarrage d'un déploiement) reprend là où il
// s'était arrêté, et un événement rejoué est sans effet (idempotent).
type Replicator struct {
	Opener StreamOpener
	Target Target
	State  StateStore
	// Resync : convergence complète local → Atlas, quand l'historique est
	// perdu ou qu'un événement ne passe pas. nil : on reprend à maintenant.
	Resync  func(ctx context.Context) error
	Backoff func(attempt int) time.Duration
	Now     func() time.Time
	Logf    func(format string, args ...any)

	mu     sync.Mutex
	status Status
	st     State
	// onRetry : appelé après chaque échec d'application (tests).
	onRetry func()
	// resyncFailures : convergences complètes ratées d'affilée.
	resyncFailures int
}

// Status : une copie de l'état courant.
func (r *Replicator) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *Replicator) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Replicator) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func (r *Replicator) backoff(n int) time.Duration {
	if r.Backoff != nil {
		return r.Backoff(n)
	}
	return DefaultBackoff(n)
}

func (r *Replicator) setError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status.LastError == "" {
		r.status.LastErrorSince = r.now()
	}
	r.status.LastError = err.Error()
}

func (r *Replicator) clearError() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.LastError, r.status.LastErrorSince = "", time.Time{}
}

// sleep attend d, ou l'annulation de ctx (faux).
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (r *Replicator) save(ctx context.Context) {
	if err := r.State.Save(ctx, r.st); err != nil {
		r.logf("dbsync: enregistrement du jeton de reprise : %v", err)
	}
}

// Run tourne jusqu'à l'annulation de ctx (et rend alors nil). Une erreur
// (replica set absent, Atlas injoignable…) est dite et retentée, jamais
// fatale : l'application continue de servir depuis la base locale.
func (r *Replicator) Run(ctx context.Context) error {
	r.mu.Lock()
	r.status.Running = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.status.Running = false
		r.mu.Unlock()
	}()

	st, err := r.State.Load(ctx)
	for err != nil {
		r.setError(fmt.Errorf("lecture de l'état : %w", err))
		if !sleep(ctx, r.backoff(1)) {
			return nil
		}
		st, err = r.State.Load(ctx)
	}
	if st != nil {
		r.st = *st
		r.mu.Lock()
		r.status.Applied, r.status.LastAppliedAt = st.Applied, st.LastAppliedAt
		r.mu.Unlock()
		if len(st.ResumeToken) == 0 {
			// Initialisée sans point de reprise : ce qui s'est écrit depuis
			// n'est connu d'aucun flux. Retentée jusqu'à réussir : reprendre
			// à « maintenant » perdrait ces écritures pour Atlas.
			for !r.resync(ctx, errors.New("aucun point de reprise enregistré")) {
				if ctx.Err() != nil {
					return nil
				}
			}
		}
	}

	failures := 0
	for ctx.Err() == nil {
		stream, err := r.Opener.Open(ctx, r.st.ResumeToken)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if IsHistoryLost(err) {
				r.resync(ctx, err)
				continue
			}
			failures++
			r.setError(fmt.Errorf("ouverture du flux : %w", err))
			r.logf("dbsync: ouverture du flux des modifications : %v", err)
			if !sleep(ctx, r.backoff(failures)) {
				return nil
			}
			continue
		}
		failures = 0
		r.clearError()
		lost, err := r.consume(ctx, stream)
		stream.Close(context.Background())
		if ctx.Err() != nil {
			r.save(context.Background())
			return nil
		}
		switch {
		case lost:
			r.resync(ctx, err)
		case err != nil:
			failures++
			r.setError(fmt.Errorf("flux des modifications : %w", err))
			r.logf("dbsync: flux des modifications : %v", err)
			if !sleep(ctx, r.backoff(failures)) {
				return nil
			}
		}
	}
	return nil
}

// consume lit le flux jusqu'à sa fin. lost : une convergence complète est
// nécessaire (historique perdu, événement qui ne passe pas).
func (r *Replicator) consume(ctx context.Context, s Stream) (lost bool, err error) {
	for s.Next(ctx) {
		raw := append(bson.Raw(nil), s.Current()...)
		ev, err := DecodeEvent(raw)
		if err != nil {
			// Illisible : rien à appliquer ; son jeton est enregistré, sinon
			// il serait relu indéfiniment.
			r.logf("%v — ignoré", err)
			r.setError(err)
		} else if ev.Op == OpInvalidate {
			r.st.ResumeToken = ev.Token
			r.save(ctx)
			return false, nil
		} else if ok, applyErr := r.applyWithRetry(ctx, ev); !ok {
			if ctx.Err() != nil {
				return false, nil
			}
			return true, applyErr
		}
		if len(ev.Token) > 0 {
			r.st.ResumeToken = ev.Token
		} else {
			r.st.ResumeToken = append(bson.Raw(nil), s.ResumeToken()...)
		}
		r.save(ctx)
	}
	if err := s.Err(); err != nil {
		return IsHistoryLost(err), err
	}
	return false, nil
}

// applyWithRetry : vrai une fois appliqué ; faux après MaxApplyAttempts
// échecs ou à l'annulation.
func (r *Replicator) applyWithRetry(ctx context.Context, ev Event) (bool, error) {
	var err error
	for attempt := 1; attempt <= MaxApplyAttempts; attempt++ {
		if err = Apply(ctx, r.Target, ev); err == nil {
			r.clearError()
			if Replicated(ev.Collection) && ev.Op != OpIgnore {
				r.st.Applied++
				r.st.LastAppliedAt = r.now()
				r.mu.Lock()
				r.status.Applied, r.status.LastAppliedAt = r.st.Applied, r.st.LastAppliedAt
				r.mu.Unlock()
			}
			return true, nil
		}
		r.setError(fmt.Errorf("application sur la réplique (%s) : %w", ev.Collection, err))
		if r.onRetry != nil {
			r.onRetry()
		}
		if attempt == MaxApplyAttempts {
			break
		}
		if !sleep(ctx, r.backoff(attempt)) {
			return false, ctx.Err()
		}
	}
	r.logf("dbsync: %s : %d échecs d'affilée (%v) — convergence complète", ev.Collection, MaxApplyAttempts, err)
	return false, err
}

// resync : jeton pris d'abord, puis convergence complète, puis reprise à ce
// jeton — ce qui s'écrit pendant la convergence est rejoué ensuite. Faux en
// cas d'échec (après une attente croissante d'un échec à l'autre).
func (r *Replicator) resync(ctx context.Context, cause error) bool {
	r.logf("dbsync: convergence complète local → Atlas (%v)", cause)
	r.setError(fmt.Errorf("convergence complète : %v", cause))
	fail := func(err error) bool {
		r.resyncFailures++
		r.setError(fmt.Errorf("convergence complète : %w", err))
		r.logf("dbsync: convergence complète : %v", err)
		sleep(ctx, r.backoff(r.resyncFailures))
		return false
	}
	token, err := CurrentToken(ctx, r.Opener)
	if err != nil {
		return fail(fmt.Errorf("jeton de départ : %w", err))
	}
	if r.Resync != nil {
		if err := r.Resync(ctx); err != nil {
			return fail(err)
		}
	}
	r.resyncFailures = 0
	r.st.ResumeToken = token
	r.save(ctx)
	r.mu.Lock()
	r.status.Resyncs++
	r.mu.Unlock()
	r.clearError()
	r.logf("dbsync: convergence complète terminée, réplication reprise")
	return true
}
