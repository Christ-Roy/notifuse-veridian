package main

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func jouerCompleter(t *testing.T, env map[string]string, entree string) error {
	t.Helper()
	return completer("mon-espace", func(k string) string { return env[k] }, func(k, v string) error { env[k] = v; return nil }, strings.NewReader(entree))
}

func TestCompleter_DansLApplication(t *testing.T) {
	env := map[string]string{"DB_HOST": "pg", "DB_USER": "app", "DB_PASSWORD": "p@ss/é:#", "DB_SSLMODE": "verify-full", "VERIDIAN_SHARED_DB": "commune",
		"ESPACE_MDP_ENTREE": "1", "ESPACE_SYSTEME_DSN": "deja-pose"}
	require.NoError(t, jouerCompleter(t, env, "s%cret\n"))
	lu := func(cle string) (hote, base, role, mdp, ssl string) {
		u, err := url.Parse(env[cle])
		require.NoError(t, err, cle)
		p, _ := u.User.Password()
		return u.Host, u.Path, u.User.Username(), p, u.Query().Get("sslmode")
	}
	for cle, attendu := range map[string][3]string{
		"ESPACE_DEDIEE_DSN":       {"/notifuse_ws_mon_espace", "app", "p@ss/é:#"},
		"ESPACE_DEDIEE_ADMIN_DSN": {"/notifuse_ws_mon_espace", "app", "p@ss/é:#"},
		"ESPACE_CLUSTER_DSN":      {"/postgres", "app", "p@ss/é:#"},
		"ESPACE_ADMIN_DSN":        {"/commune", "app", "p@ss/é:#"},
		"ESPACE_PARTAGEE_DSN":     {"/commune", roleDeplacement, "s%cret"},
	} {
		h, b, r, m, s := lu(cle)
		require.Equal(t, [5]string{"pg:5432", attendu[0], attendu[1], attendu[2], "verify-full"}, [5]string{h, b, r, m, s}, cle)
	}
	require.Equal(t, "notifuse_ws_mon_espace", env["ESPACE_BASE_CANONIQUE"])
	require.Equal(t, "deja-pose", env["ESPACE_SYSTEME_DSN"], "une variable posée à la main n'est jamais remplacée")
}

func TestCompleter_SansMotDePasse(t *testing.T) {
	env := map[string]string{"DB_HOST": "pg", "VERIDIAN_SHARED_DB": "commune", "ESPACE_MDP_ENTREE": "1"}
	require.ErrorContains(t, jouerCompleter(t, env, "\n"), "entrée standard")
	delete(env, "ESPACE_MDP_ENTREE")
	require.NoError(t, jouerCompleter(t, env, ""))
	require.Empty(t, env["ESPACE_PARTAGEE_DSN"], "jamais le compte de l'application à la place du rôle de déplacement")
}

func TestCompleter_HorsDeLApplication(t *testing.T) {
	env := map[string]string{}
	require.NoError(t, jouerCompleter(t, env, ""))
	require.Empty(t, env)
}

func TestExecuter_Usage(t *testing.T) {
	require.Error(t, executer(nil))
	require.ErrorContains(t, executer([]string{"inconnue", "ws"}), "commande inconnue")
}

func TestSurBase(t *testing.T) {
	d, err := surBase("postgres://notifuse_deplace:m%25p@pg:5432/commune?sslmode=verify-full", "notifuse_retour_a")
	require.NoError(t, err)
	require.Equal(t, "postgres://notifuse_deplace:m%25p@pg:5432/notifuse_retour_a?sslmode=verify-full", d)
	_, err = surBase("", "x")
	require.Error(t, err)
}

func TestFermeEnProduction(t *testing.T) {
	for _, cmd := range []string{"deplacer", "ramener", "restaurer", "nettoyer", "degeler", "droits", "inconnue"} {
		require.ErrorContains(t, fermeEnProduction(cmd, "prod", "production"), "fermé en production", cmd)
		require.Error(t, fermeEnProduction(cmd, "", "Production"), cmd)
		require.NoError(t, fermeEnProduction(cmd, "staging", "staging"), cmd)
	}
	require.NoError(t, fermeEnProduction("comparer", "prod", "production"))
	t.Setenv("DEPLOY_ENV", "prod")
	require.ErrorContains(t, executer([]string{"ramener", "ws", "/app/data/a"}), "fermé en production", "la porte est bien sur le chemin de la commande")
}
