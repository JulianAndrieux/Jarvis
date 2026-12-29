// Package usagelimit décrit la limite d'usage de Claude (« You've hit your
// 5-hour limit · resets 6:40pm ») : l'erreur typée que rend Claude Code, le
// calcul de l'heure de reprise et un suivi en mémoire de la pause, partagé
// par les tickets, l'assistant et l'interface. Paquet feuille : claudecode
// importe tickets et assistant, qui ne peuvent donc pas importer claudecode.
package usagelimit

import (
	"errors"
	"sync"
	"time"
)

// Error : Claude a refusé la session faute de crédits d'usage.
type Error struct {
	ResetAt time.Time // zéro : heure de remise à zéro inconnue
	Text    string    // le message de Claude Code, tel quel
}

func (e *Error) Error() string { return "claude code : limite d'usage atteinte — " + e.Text }

// As retrouve une limite d'usage dans la chaîne d'erreurs.
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e, true
	}
	return nil, false
}

// ResumeMargin : délai après la remise à zéro annoncée avant de reprendre.
const ResumeMargin = 2 * time.Minute

// RetryUnknown : délai avant un nouvel essai quand l'heure est inconnue.
const RetryUnknown = 30 * time.Minute

// ResumeAt : l'heure de remise à zéro + ResumeMargin si elle est connue et
// future ; sinon now + RetryUnknown.
func ResumeAt(e *Error, now time.Time) time.Time {
	if e != nil && !e.ResetAt.IsZero() && e.ResetAt.After(now) {
		return e.ResetAt.Add(ResumeMargin)
	}
	return now.Add(RetryUnknown)
}

// Clock : l'heure affichée (heure locale de l'hôte, comme le reste de
// l'interface).
func Clock(t time.Time) string { return t.Local().Format("15:04") }

// Message : la phrase montrée à l'utilisateur.
func Message(e *Error, now time.Time) string {
	at := ResumeAt(e, now)
	if e == nil || e.ResetAt.IsZero() || !e.ResetAt.After(now) {
		return "Limite d'usage de Claude atteinte (heure de remise à zéro inconnue), nouvel essai possible vers " + Clock(at)
	}
	return "Limite d'usage de Claude atteinte, de nouveau disponible vers " + Clock(at)
}

// Tracker : jusqu'à quand Claude est en pause. Le zéro est prêt à
// l'emploi ; un Tracker nil ne fait rien.
type Tracker struct {
	mu    sync.Mutex
	until time.Time
	// Now : l'horloge (nil : time.Now).
	Now func() time.Time
}

func (t *Tracker) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Pause note une pause jusqu'à until (la plus tardive l'emporte).
func (t *Tracker) Pause(until time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if until.After(t.until) {
		t.until = until
	}
}

// Until : la fin de la pause en cours ; false sans pause, ou si elle est
// passée.
func (t *Tracker) Until() (time.Time, bool) {
	if t == nil {
		return time.Time{}, false
	}
	t.mu.Lock()
	until := t.until
	t.mu.Unlock()
	if until.IsZero() || !until.After(t.now()) {
		return time.Time{}, false
	}
	return until, true
}

// Clear lève la pause (une session a repris).
func (t *Tracker) Clear() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.until = time.Time{}
}
