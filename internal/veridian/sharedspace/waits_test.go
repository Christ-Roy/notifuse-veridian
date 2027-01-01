package sharedspace

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

type journal struct {
	lignes *[]string
	champs string
}

func (j journal) note(niveau string) { *j.lignes = append(*j.lignes, niveau+j.champs) }
func (j journal) Debug(string)       { j.note("debug") }
func (j journal) Info(string)        { j.note("info") }
func (j journal) Warn(string)        { j.note("warn") }
func (j journal) Error(string)       { j.note("error") }
func (j journal) Fatal(string)       { j.note("fatal") }
func (j journal) WithField(k string, v interface{}) logger.Logger {
	j.champs += fmt.Sprintf(" %s=%v", k, v)
	return j
}
func (j journal) WithFields(map[string]interface{}) logger.Logger { return j }

// Chaque minute ne dit que SES attentes (les compteurs de Go sont cumulés), se tait quand personne n'a attendu, et avertit quand cela se voit.
func TestWaits_DitLAttenteDeLaMinute(t *testing.T) {
	var vu []string
	var w Waits
	releve := func(n int64, d time.Duration) []string {
		vu = nil
		w.Report(sql.DBStats{MaxOpenConnections: 20, InUse: 20, WaitCount: n, WaitDuration: d}, journal{lignes: &vu})
		return vu
	}
	require.Equal(t, []string{"info plafond=20"}, releve(0, 0), "la mesure s'annonce une fois")
	require.Empty(t, releve(0, 0), "personne n'a attendu : silence")
	require.Equal(t, []string{"info attentes=10 attente_moyenne_ms=5 prises=20 plafond=20"}, releve(10, 50*time.Millisecond))
	require.Empty(t, releve(10, 50*time.Millisecond), "rien de neuf : silence, le cumul ne se répète pas")
	require.Equal(t, []string{"warn attentes=2 attente_moyenne_ms=400 prises=20 plafond=20"}, releve(12, 850*time.Millisecond))
}
