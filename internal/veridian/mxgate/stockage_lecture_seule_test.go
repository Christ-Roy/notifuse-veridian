package mxgate

import (
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// Stockage en lecture seule (base dédiée gelée pour un déplacement, SQLSTATE 25006) : l'émetteur doit réessayer, donc la
// porte répond 4xx (451), jamais 5xx (un 5xx ferait rejeter définitivement le mail reçu pendant le gel).
func TestStockageEnLectureSeuleRepond451(t *testing.T) {
	f := &fake{err: &pq.Error{Code: "25006", Message: "cannot execute INSERT in a read-only transaction"}}
	l := &lister{ws: []*domain.Workspace{ws("a", "jc@boite.fr")}}
	err := send(start(t, f, l), "jc@boite.fr")
	if err == nil {
		t.Fatal("un stockage en lecture seule doit faire refuser le message")
	}
	if !strings.HasPrefix(err.Error(), "451") {
		t.Fatalf("réponse %v : attendu 451 (réessayer), pas 5xx", err)
	}
	if len(f.got) != 0 {
		t.Fatalf("rien ne doit être rangé : %v", f.got)
	}
}
