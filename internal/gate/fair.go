package gate

import (
	"context"
	"fmt"
	"sync"

	"github.com/JulianAndrieux/Jarvis/internal/tenancy"
)

// Priority classe les travaux en attente de la porte. Un travail de
// priorité basse (traitement IA demandé sur des documents déjà indexés,
// import en masse) n'est servi que si aucun travail normal n'attend.
//
// Pas de préemption : un travail de priorité basse commencé garde la porte
// jusqu'à sa fin — couper une inférence en cours la perdrait.
type Priority int

const (
	PriorityNormal Priority = iota
	PriorityLow
	priorityCount
)

// roundRobin est une file équitable entre environnements : un tourniquet
// entre environnements, l'ordre d'arrivée à l'intérieur de chacun.
type roundRobin struct {
	waiting    map[tenancy.EnvID][]chan struct{}
	order      []tenancy.EnvID
	lastServed int
}

func (q *roundRobin) init() {
	q.waiting = map[tenancy.EnvID][]chan struct{}{}
	// -1 : personne n'a encore été servi, donc la première libération
	// part du premier environnement qui s'est mis en file (sans quoi le
	// tourniquet sauterait son tour).
	q.lastServed = -1
}

func (q *roundRobin) push(env tenancy.EnvID, turn chan struct{}) {
	q.waiting[env] = append(q.waiting[env], turn)
	for _, e := range q.order {
		if e == env {
			return
		}
	}
	q.order = append(q.order, env)
}

// pop rend le prochain rang du tourniquet.
func (q *roundRobin) pop() (chan struct{}, bool) {
	n := len(q.order)
	for i := 1; i <= n; i++ {
		idx := (q.lastServed + i) % n
		env := q.order[idx]
		queue := q.waiting[env]
		if len(queue) == 0 {
			continue
		}
		q.waiting[env] = queue[1:]
		q.lastServed = idx
		return queue[0], true
	}
	return nil, false
}

// remove retire un rang ; false s'il n'y était plus (déjà servi).
func (q *roundRobin) remove(env tenancy.EnvID, turn chan struct{}) bool {
	queue := q.waiting[env]
	for i, c := range queue {
		if c == turn {
			q.waiting[env] = append(queue[:i:i], queue[i+1:]...)
			return true
		}
	}
	return false
}

// AcquireFair attend son tour (priorité normale) dans une file **équitable
// entre environnements**, puis charge le profil de modèles demandé.
//
// Pourquoi pas la file unique d'Acquire : les modèles locaux ne servent
// qu'un travail à la fois (les serveurs llama.cpp échouent sous charge
// concurrente sur ce matériel, cf. jalon 21 bis) et un document de cinq
// pages scannées les occupe une vingtaine de minutes. En FIFO, un
// environnement qui dépose dix documents fait attendre tous les autres
// derrière ses dix traitements. Le tourniquet donne son tour à chaque
// environnement à tour de rôle ; à l'intérieur d'un environnement, l'ordre
// d'arrivée est conservé.
//
// L'inférence reste sérialisée pour toujours sur cette machine : ce
// mécanisme ne la rend pas plus rapide, il la rend équitable.
func (g *Gate) AcquireFair(ctx context.Context, profile string, env tenancy.EnvID) (func(), error) {
	return g.AcquireFairPriority(ctx, profile, env, PriorityNormal)
}

// AcquireFairPriority est AcquireFair avec une priorité : à chaque
// libération, la file normale est servie d'abord, la file basse ensuite.
// Les deux files sont tenues par le même verrou et le même compteur de
// places : un seul mécanisme, jamais deux travaux de trop.
func (g *Gate) AcquireFairPriority(ctx context.Context, profile string, env tenancy.EnvID, prio Priority) (func(), error) {
	if prio < 0 || prio >= priorityCount {
		prio = PriorityNormal
	}
	g.fairOnce.Do(func() {
		for i := range g.queues {
			g.queues[i].init()
		}
	})

	g.mu.Lock()
	if g.held < g.slotCount() && g.pending == 0 {
		// De la place, et personne devant : on prend tout de suite.
		g.held++
		g.mu.Unlock()
		return g.enter(ctx, profile)
	}
	// Sinon on prend un rang dans la file de son environnement.
	turn := make(chan struct{})
	g.queues[prio].push(env, turn)
	g.pending++
	g.mu.Unlock()

	select {
	case <-turn:
		return g.enter(ctx, profile)
	case <-ctx.Done():
		// Retirer son rang : sans ça, la place lui serait donnée plus tard et
		// personne ne la libérerait.
		g.withdraw(prio, env, turn)
		return nil, fmt.Errorf("gate: attente annulée: %w", ctx.Err())
	}
}

// enter charge le profil demandé et rend la fonction de libération. Si la
// bascule échoue, la place est rendue : sinon la porte resterait occupée
// par un travail qui ne peut pas commencer.
//
// Un profil vide ne déclenche aucune bascule : certains appelants veulent
// seulement attendre le calme, pas changer les modèles chargés.
func (g *Gate) enter(ctx context.Context, profile string) (func(), error) {
	if g.Switch != nil && profile != "" {
		if err := g.Switch(ctx, profile); err != nil {
			g.releaseFair()
			return nil, err
		}
	}
	var once sync.Once
	return func() { once.Do(g.releaseFair) }, nil
}

// releaseFair passe la main au prochain rang : file normale d'abord,
// tourniquet entre environnements dans chaque file.
func (g *Gate) releaseFair() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held > 0 {
		g.held--
	}
	if g.pending == 0 {
		return
	}
	for i := range g.queues {
		if turn, ok := g.queues[i].pop(); ok {
			g.pending--
			g.held++
			close(turn)
			return
		}
	}
	// Des rangs comptés mais aucune file : plus personne n'attend.
	g.pending = 0
}

// slotCount : le nombre de travaux servis en parallèle (appelé sous verrou).
func (g *Gate) slotCount() int {
	if g.slots <= 0 {
		return 1
	}
	return g.slots
}

// withdraw retire un rang d'attente abandonné (contexte annulé).
func (g *Gate) withdraw(prio Priority, env tenancy.EnvID, turn chan struct{}) {
	g.mu.Lock()
	if g.queues[prio].remove(env, turn) {
		g.pending--
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	// Déjà servi entre-temps : on tient la porte sans le savoir, il faut la
	// rendre, sinon elle ne se libérerait jamais.
	g.releaseFair()
}
