package sharedmove

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// LeverGelsEntretien : ce que l'entretien du chef lève à chaque passage, et rien d'autre. Les gels de déplacement au bail
// échu (adm : connexion propriétaire de la base dédiée, tenue par l'appelant), puis les gels partagés d'un espace ramené
// au bail échu. Chaque levée écrit une ligne en warn : un gel levé sans trace serait invisible.
func LeverGelsEntretien(ctx context.Context, sys, owner *sql.DB, adm func(base string) (*sql.DB, error), journal logger.Logger) error {
	exp, errExp := LeverGelsExpires(ctx, sys, adm)
	for _, b := range exp {
		journal.WithField("base", b).Warn("base partagée : gel d'un déplacement au bail échu levé, la base dédiée reprend ses écritures")
	}
	partages, errPart := LeverGelsPartagesEchusLeves(ctx, sys, owner)
	for _, w := range partages {
		journal.WithField("workspace", w).Warn("base partagée : gel partagé d'un espace ramené levé (bail échu, espace de retour dans sa base dédiée)")
	}
	return errors.Join(errExp, errPart)
}
