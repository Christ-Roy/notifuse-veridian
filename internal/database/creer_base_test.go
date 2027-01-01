package database

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
)

// Le nom part dans un CREATE DATABASE sans guillemets : tout ce qui n'est pas lettre, chiffre ou souligné est refusé avant toute connexion.
func TestCreerBaseNommee_NomRefuse(t *testing.T) {
	cfg := &config.DatabaseConfig{Host: "127.0.0.1", Port: 1, User: "u", SSLMode: "disable"}
	for _, nom := range []string{"", "a b", `a"b`, "a;DROP DATABASE x", "a-b", strings.Repeat("a", 64)} {
		require.ErrorContains(t, CreerBaseNommee(cfg, nom, "ws"), "nom de base refusé", nom)
	}
	err := CreerBaseNommee(cfg, "notifuse_retour_ws1", "ws1")
	require.Error(t, err, "aucun serveur ici")
	require.NotContains(t, err.Error(), "refusé", "un nom normal va jusqu'à la connexion")
}

func TestDSNBase(t *testing.T) {
	cfg := &config.DatabaseConfig{Host: "h", Port: 5432, User: "u", Password: "essai", SSLMode: "verify-full"}
	require.Equal(t, "postgres://u:essai@h:5432/notifuse_retour_a?sslmode=verify-full", DSNBase(cfg, "notifuse_retour_a"))
}
