package queue

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Échelle de réveils (25/12/2026, mesure de capacité de l'infra) : une entrée qui attend son tour de DÉBIT (débit de
// la classe du destinataire, étalement du profil) était replanifiée à l'arrivée du prochain jeton. Toutes les entrées
// de la même attente se réveillaient donc ensemble, alors qu'une seule pouvait partir : mesuré en prod le 25/12,
// un espace client (3 322 entrées en attente de débit) faisait 127 des 210 transactions par seconde des bases d'espace,
// 2,5 millions de reports cumulés, environ 1 100 par entrée.
//
// Chaque entrée bloquée reçoit désormais le créneau SUIVANT de son attente (profil, porte, classe) : le premier au
// prochain jeton, puis un pas nominal (60/débit, ou l'intervalle d'étalement) plus loin pour chacune des suivantes.
// Le débit ne change pas : un créneau par pas, comme le jeton. Une entrée n'est relue qu'à son tour. Borné à
// veridianWakeLadderMax : au-delà, l'entrée est relue à la borne (jamais oubliée).
//
// En mémoire, comme les jetons : seul l'exemplaire leader envoie (fiche 101). Un redémarrage remet l'échelle à zéro ;
// l'effet est un réveil groupé une fois, pas une perte.

const veridianWakeLadderMax = time.Hour

// Étalement (porte « pacing ») : les premières entrées d'un profil ne prennent pas de créneau d'avance (02/01/2027, mesuré par le Hub en prod :
// quatre mails dus en 15 minutes, le quatrième jamais parti). Leur pas se calcule sur le plan lu au moment du premier envoi ; si le stock était
// encore en train d'arriver, ou la dispersion tirée longue, l'échelle figeait ce pas pour toutes, et la dernière tombait après la fermeture.
// Ces entrées sont donc relues à leur créneau, et au plus tard quand le plan se relit : l'attente raccourcit quand le stock grossit ou que la
// fenêtre avance. Les suivantes gardent l'échelle, qui protège les bases.
//
// Éteint par défaut (un seul changement du moteur d'envoi à la fois) : VERIDIAN_PACING_RELECTURE=on l'ouvre à tous, une liste d'espaces
// séparés par des virgules à ceux-là seulement. Identifiants exacts : un client choisit le nom du sien, un préfixe en ouvrirait par surprise.
const (
	veridianPacedNearMax    = 10
	veridianPacedNearReread = veridianPacingPlanTTL
	veridianPacedRereadEnv  = "VERIDIAN_PACING_RELECTURE"
)

// veridianPacedRereadOn : la relecture de près est-elle ouverte à cet espace ?
func veridianPacedRereadOn(workspaceID string) bool {
	v := strings.TrimSpace(os.Getenv(veridianPacedRereadEnv))
	if strings.EqualFold(v, "on") {
		return true
	}
	for _, id := range strings.Split(v, ",") {
		if workspaceID != "" && strings.TrimSpace(id) == workspaceID {
			return true
		}
	}
	return false
}

type veridianWakeLadder struct {
	mu      sync.Mutex
	horizon map[string]time.Time
	near    map[string]map[string]time.Time // profil -> entrée -> réveil
	calls   int
}

// nextFor rend le délai d'une entrée bloquée : relue de près pour les premières d'un étalement, l'échelle sinon.
func (l *veridianWakeLadder) nextFor(workspaceID, key, entryID string, now time.Time, base, step time.Duration) time.Duration {
	profile, _, paced := strings.Cut(key, "|"+domain.VeridianGatePacing+"|")
	if l == nil || !paced || step <= 0 || !veridianPacedRereadOn(workspaceID) {
		return l.next(key, now, base, step)
	}
	l.mu.Lock()
	near := l.near[profile]
	for id, wake := range near {
		if wake.Add(veridianPacedNearReread).Before(now) {
			delete(near, id) // partie, annulée ou retenue par une autre porte : sa place se libère
		}
	}
	if _, mine := near[entryID]; mine || len(near) < veridianPacedNearMax {
		if near == nil {
			if l.near == nil {
				l.near = map[string]map[string]time.Time{}
			}
			near = map[string]time.Time{}
			l.near[profile] = near
		}
		d := min(base, veridianPacedNearReread)
		near[entryID] = now.Add(d)
		l.mu.Unlock()
		return d
	}
	l.mu.Unlock()
	return l.next(key, now, base, step)
}

// Une échelle par ouvrier (worker.go est gelé : pas de champ ajouté). En prod, un seul ouvrier par exemplaire ; en
// essai, chaque ouvrier a la sienne, aucun créneau ne passe d'un essai à l'autre.
var wakeLadders sync.Map // *EmailQueueWorker -> *veridianWakeLadder

func (w *EmailQueueWorker) veridianWakeLadder() *veridianWakeLadder {
	if l, ok := wakeLadders.Load(w); ok {
		return l.(*veridianWakeLadder)
	}
	l, _ := wakeLadders.LoadOrStore(w, &veridianWakeLadder{horizon: map[string]time.Time{}})
	return l.(*veridianWakeLadder)
}

// next rend le délai de l'entrée : le premier créneau libre de key au plus tôt à now+base, et réserve le créneau.
// step <= 0 ou key vide : base (pas d'échelle, comportement d'avant).
func (l *veridianWakeLadder) next(key string, now time.Time, base, step time.Duration) time.Duration {
	if l == nil || key == "" || step <= 0 {
		return base
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.calls%1000 == 0 { // ménage : les attentes écoulées n'ont plus de créneau à garder
		for k, h := range l.horizon {
			if h.Before(now) {
				delete(l.horizon, k)
			}
		}
	}
	wake := now.Add(base)
	if h, ok := l.horizon[key]; ok && h.After(wake) {
		wake = h
	}
	d := wake.Sub(now)
	if d > veridianWakeLadderMax {
		return veridianWakeLadderMax // l'échelle est pleine : relue à la borne, créneau non réservé
	}
	l.horizon[key] = wake.Add(step)
	return d
}

// veridianWaitKey : l'attente d'une porte de débit, pour l'échelle. Vide si la porte n'est pas une attente de débit.
func veridianWaitKey(profileID string, v *veridianGateVerdict) (string, time.Duration) {
	if v == nil || v.Step <= 0 || profileID == "" {
		return "", 0
	}
	class := v.Detail
	if i := strings.IndexByte(class, ' '); i >= 0 {
		class = class[:i] // « class=google (instant d'envoi dispersé) » et « class=google » : la même attente
	}
	return profileID + "|" + v.Gate + "|" + class, v.Step
}
