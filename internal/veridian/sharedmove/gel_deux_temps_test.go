package sharedmove

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Fiche 128, gel en deux temps. Un envoi en vol (file « processing ») et une file due sont modelés par des transactions SQL
// faites avec le propriétaire, comme le worker : la prise en charge, le SMTP (sommeil), puis le marquage et l'historique.

// fileDansLEspace : une ligne due dans la partagée, écrite par le propriétaire avec le contexte de l'espace.
func fileDansLEspace(t *testing.T, m *monde, ws, id string) {
	t.Helper()
	require.NoError(t, avecEspace(context.Background(), m.proprio, ws, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO email_queue (id, workspace_id, status, source_type, source_id, integration_id,
			provider_kind, contact_email, message_id, template_id, payload)
			VALUES ($1, $2, 'pending', 'broadcast', 'src-1', 'integ-1', 'smtp', 'p@exemple.fr', '<m@exemple.fr>', 'tpl-1', '{}')`, id, ws)
		return err
	}))
}

// prendEnCharge : le worker passe une ligne en « processing » (la prise en charge d'un envoi). Rend l'erreur de la base.
func prendEnCharge(m *monde, ws, id string) error {
	return avecEspace(context.Background(), m.proprio, ws, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `UPDATE email_queue SET status = 'processing', attempts = attempts + 1, updated_at = NOW()
			WHERE workspace_id = $1 AND id = $2`, ws, id)
		return err
	})
}

// ecritHistorique : une écriture d'après envoi (message sortant) par le propriétaire, avec le contexte de l'espace.
func ecritHistorique(m *monde, ws, id string) error {
	return avecEspace(context.Background(), m.proprio, ws, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at, workspace_id)
			VALUES ($1, 'out', 'sent', 'fil-gel', now(), $2)`, id, ws)
		return err
	})
}

// marqueEnvoye : le marquage après envoi (la ligne est supprimée, comme MarkAsSent).
func marqueEnvoye(m *monde, ws, id string) error {
	return avecEspace(context.Background(), m.proprio, ws, nil, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `DELETE FROM email_queue WHERE workspace_id = $1 AND id = $2`, ws, id)
		return err
	})
}

func phaseGel(t *testing.T, m *monde, ws string) string {
	t.Helper()
	var phase string
	require.NoError(t, m.admin.QueryRow(`SELECT phase FROM veridian_espace_gel WHERE workspace_id = $1`, ws).Scan(&phase))
	return phase
}

// Phase « vidange » : la prise en charge est refusée, l'historique s'écrit ; phase « gel » : tout est refusé.
func TestGelVidangeRefuseLaPriseSeulement(t *testing.T) {
	m := monter(t)
	src := dedie(t)
	ws := "dv1"
	allerEtNeDansLaPartagee(t, m, src, ws)
	fileDansLEspace(t, m, ws, "vd-1")

	_, err := m.admin.Exec(`INSERT INTO veridian_espace_gel (workspace_id, outil, phase) VALUES ($1, 'essai', 'vidange')`, ws)
	require.NoError(t, err)

	require.True(t, EstGele(prendEnCharge(m, ws, "vd-1")), "en vidange, une prise en charge est refusée (25006)")
	require.NoError(t, ecritHistorique(m, ws, "vd-msg-1"), "en vidange, l'historique d'un envoi déjà parti s'écrit")
	require.NoError(t, marqueEnvoye(m, ws, "vd-1"), "en vidange, le marquage après envoi s'écrit")

	_, err = m.admin.Exec(`UPDATE veridian_espace_gel SET phase = 'gel' WHERE workspace_id = $1`, ws)
	require.NoError(t, err)
	require.True(t, EstGele(ecritHistorique(m, ws, "vd-msg-2")), "en phase gel, toute écriture est refusée")
	require.NoError(t, LeverGelShared(context.Background(), m.admin, ws))
}

// Envoi lent (SMTP 3 s) avec le gel demandé PENDANT l'envoi : le mail part une fois, la ligne est marquée, l'historique
// est écrit, l'automation est prévenue, et le gel finit posé.
func TestGelAttendLEnvoiEnVolSansLecouper(t *testing.T) {
	scenarioEnvoiEnVol(t, "dv2", 3*time.Second)
}

// Variante : l'envoi dure PLUS que la grâce (5 s). Sans l'attente de la file, la phase « gel » serait posée pendant l'envoi.
func TestGelAttendLEnvoiPlusLongQueLaGrace(t *testing.T) {
	scenarioEnvoiEnVol(t, "dv5", 8*time.Second)
}

func scenarioEnvoiEnVol(t *testing.T, ws string, smtpDuree time.Duration) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	allerEtNeDansLaPartagee(t, m, src, ws)
	fileDansLEspace(t, m, ws, "lent-1")
	require.NoError(t, prendEnCharge(m, ws, "lent-1"), "l'envoi est pris en charge avant le gel")

	var mu sync.Mutex
	var smtp, prevenus int
	var errEcriture error
	fini := make(chan struct{})
	go func() {
		defer close(fini)
		time.Sleep(smtpDuree) // SMTP lent : le faux serveur accepte le mail
		mu.Lock()
		smtp++
		mu.Unlock()
		if err := marqueEnvoye(m, ws, "lent-1"); err != nil {
			errEcriture = err
			return
		}
		if err := ecritHistorique(m, ws, "lent-msg-1"); err != nil {
			errEcriture = err
			return
		}
		mu.Lock()
		prevenus++
		mu.Unlock()
	}()

	// Borné : un gel qui ne finit jamais fait échouer l'essai, au lieu de bloquer la suite.
	bmax, annuler := context.WithTimeout(ctx, 60*time.Second)
	defer annuler()
	debut := time.Now()
	require.NoError(t, PoserGelShared(bmax, m.admin, ws, "outil-lent"), "le gel attend la fin de l'envoi en vol")
	require.GreaterOrEqual(t, time.Since(debut), smtpDuree)
	<-fini
	require.NoError(t, errEcriture, "l'écriture d'après envoi n'est pas refusée par le gel")
	require.Equal(t, 1, smtp, "le mail part une fois")
	require.Equal(t, 1, prevenus, "l'automation est prévenue une fois")
	require.Equal(t, "gel", phaseGel(t, m, ws), "le gel finit posé")
	var historique int
	require.NoError(t, m.admin.QueryRow(`SELECT COUNT(*) FROM veridian_mail_message WHERE workspace_id = $1 AND id = 'lent-msg-1'`, ws).Scan(&historique))
	require.Equal(t, 1, historique, "l'historique est écrit")
	require.NoError(t, LeverGelShared(ctx, m.admin, ws))
}

// Une ligne due pendant le gel : la prise en charge est refusée, la ligne reste due, et part une seule fois après la levée.
func TestGelLigneDueNePartQuUneFois(t *testing.T) {
	m := monter(t)
	src := dedie(t)
	ws := "dv3"
	allerEtNeDansLaPartagee(t, m, src, ws)
	fileDansLEspace(t, m, ws, "due-1")
	_, err := m.admin.Exec(`INSERT INTO veridian_espace_gel (workspace_id, outil, phase) VALUES ($1, 'essai', 'gel')`, ws)
	require.NoError(t, err)

	require.True(t, EstGele(prendEnCharge(m, ws, "due-1")), "gelé : pas de prise en charge, donc pas de SMTP")
	var statut string
	require.NoError(t, m.admin.QueryRow(`SELECT status FROM email_queue WHERE workspace_id = $1 AND id = 'due-1'`, ws).Scan(&statut))
	require.Equal(t, "pending", statut, "la ligne reste due")

	require.NoError(t, LeverGelShared(context.Background(), m.admin, ws))
	require.NoError(t, prendEnCharge(m, ws, "due-1"), "après la levée, la ligne se prend")
	require.NoError(t, marqueEnvoye(m, ws, "due-1"))
}

// Délai de vidange dépassé (envoi qui dure plus que le délai) : la ligne de gel est retirée, rien n'est perdu, et
// l'essai suivant pose le gel une fois l'envoi fini.
func TestGelVidangeDelaiRetireSansPerte(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "dv4"
	allerEtNeDansLaPartagee(t, m, src, ws)
	fileDansLEspace(t, m, ws, "long-1")
	require.NoError(t, prendEnCharge(m, ws, "long-1"))

	prev := DelaiVidange
	DelaiVidange = 500 * time.Millisecond
	t.Cleanup(func() { DelaiVidange = prev })

	err := tenterGelShared(ctx, m.admin, ws, "outil-long", time.Second)
	require.ErrorIs(t, err, ErrGelInstable, "l'envoi dépasse le délai : l'essai rend ErrGelInstable, à réessayer")
	require.False(t, gelPose(t, m, ws), "la ligne de gel est retirée au dépassement")

	require.NoError(t, marqueEnvoye(m, ws, "long-1"), "l'envoi finit après le délai : rien n'a été bloqué")
	require.NoError(t, PoserGelShared(ctx, m.admin, ws, "outil-long"), "l'essai suivant pose le gel")
	require.Equal(t, "gel", phaseGel(t, m, ws))
	require.NoError(t, LeverGelShared(ctx, m.admin, ws))
}

// Gel d'une base DÉDIÉE : une écriture d'après envoi (historique) faite juste après la disparition de la ligne « processing »
// finit avant la lecture seule : la grâce sous le verrou le garantit.
func TestGelDedieeLaisseFinirLEcritureApresEnvoi(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	nom, err := nomBase(ctx, src)
	require.NoError(t, err)
	_, err = src.ExecContext(ctx, `INSERT INTO email_queue (id, status, source_type, source_id, integration_id,
		provider_kind, contact_email, message_id, template_id, payload)
		VALUES ('ded-1', 'processing', 'broadcast', 'src-1', 'integ-1', 'smtp', 'p@exemple.fr', '<m@exemple.fr>', 'tpl-1', '{}')`)
	require.NoError(t, err)

	ecriture := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		// MarkAsSent : la ligne part (DELETE), puis l'historique, 1,5 s plus tard.
		_, _ = src.ExecContext(ctx, `DELETE FROM email_queue WHERE id = 'ded-1'`)
		time.Sleep(1300 * time.Millisecond)
		_, err := src.ExecContext(ctx, `INSERT INTO veridian_mail_message (id, direction, kind, thread_id, occurred_at)
			VALUES ('ded-histo', 'out', 'sent', 'fil-ded', now())`)
		ecriture <- err
	}()

	liberer, err := geler(ctx, src, nom) // DedieeAdm : la connexion à la base dédiée, comme dans Deplacer
	require.NoError(t, err)
	require.NoError(t, <-ecriture, "l'historique d'après envoi est écrit avant la lecture seule")
	require.NoError(t, liberer())
	_ = m
}

// Câblage de l'entretien (point 5) : un gel au bail échu, sur un espace ramené, est levé par LeverGelsEntretien (ce que
// veridianSharedSweep appelle à chaque passage du chef). Le bail échu et le gel restent comptés ; le voisin n'est pas touché.
func TestEntretienLeveLeGelAuBailEchu(t *testing.T) {
	ctx := context.Background()
	m := monter(t)
	src := dedie(t)
	ws := "ent1"
	allerEtNeDansLaPartagee(t, m, src, ws)
	require.NoError(t, PoserGelShared(ctx, m.admin, ws, "outil-ent"))
	require.True(t, gelPose(t, m, ws))
	_, err := m.sys.ExecContext(ctx, `INSERT INTO veridian_espace_bail (workspace_id, outil, base, echeance)
		VALUES ($1, 'outil-ent', 'base-ent', now() - interval '1 minute')`, ws)
	require.NoError(t, err)

	require.NoError(t, LeverGelsEntretien(ctx, m.sys, m.proprio, func(string) (*sql.DB, error) { return nil, nil },
		logger.NewLoggerWithLevel("disabled")))
	require.False(t, gelPose(t, m, ws), "l'entretien lève le gel au bail échu")
	var bails int
	require.NoError(t, m.sys.QueryRow(`SELECT COUNT(*) FROM veridian_espace_bail WHERE workspace_id = $1`, ws).Scan(&bails))
	require.Zero(t, bails, "le bail échu est rendu")
}
