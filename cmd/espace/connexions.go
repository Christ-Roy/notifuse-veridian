package main

import (
	"bufio"
	"errors"
	"io"
	"net/url"
	"strings"

	"github.com/Notifuse/notifuse/internal/veridian/sharedmove"
)

// roleDeplacement : le compte qui écrit une copie dans la base partagée (fiche 128). Ses droits ne sont jamais donnés à l'application.
const roleDeplacement = sharedmove.RoleDeplacement

// completer remplit les variables ESPACE_* manquantes depuis les réglages de l'application : dans un de ses conteneurs, l'outil n'a besoin que
// de l'identifiant de l'espace. Une variable déjà posée n'est jamais remplacée. Hors de l'application (pas de DB_HOST), rien ne change.
// Le mot de passe du rôle de déplacement n'est PAS dans l'application : il arrive sur l'entrée standard (ESPACE_MDP_ENTREE=1), une ligne.
func completer(ws string, lire func(string) string, poser func(string, string) error, entree io.Reader) error {
	hote := lire("DB_HOST")
	if hote == "" {
		return nil
	}
	ou := func(cle, defaut string) string {
		if v := lire(cle); v != "" {
			return v
		}
		return defaut
	}
	dsn := func(role, mdp, base string) string {
		u := url.URL{Scheme: "postgres", User: url.UserPassword(role, mdp), Host: hote + ":" + ou("DB_PORT", "5432"), Path: "/" + base,
			RawQuery: "sslmode=" + url.QueryEscape(ou("DB_SSLMODE", "require"))}
		return u.String()
	}
	app, mdp := lire("DB_USER"), lire("DB_PASSWORD")
	canonique := ou("DB_PREFIX", "notifuse") + "_ws_" + strings.ReplaceAll(ws, "-", "_")
	v := map[string]string{
		"ESPACE_BASE_CANONIQUE":   canonique,
		"ESPACE_DEDIEE_DSN":       dsn(app, mdp, canonique),
		"ESPACE_DEDIEE_ADMIN_DSN": dsn(app, mdp, canonique),
		"ESPACE_SYSTEME_DSN":      dsn(app, mdp, ou("DB_NAME", "notifuse_system")),
		"ESPACE_CLUSTER_DSN":      dsn(app, mdp, "postgres"),
	}
	if partagee := lire("VERIDIAN_SHARED_DB"); partagee != "" {
		v["ESPACE_ADMIN_DSN"] = dsn(app, mdp, partagee)
		if lire("ESPACE_MDP_ENTREE") == "1" {
			ligne, err := bufio.NewReader(entree).ReadString('\n')
			if ligne = strings.TrimRight(ligne, "\r\n"); ligne == "" || (err != nil && err != io.EOF) {
				return errors.New("mot de passe du rôle de déplacement attendu sur l'entrée standard")
			}
			v["ESPACE_PARTAGEE_DSN"] = dsn(roleDeplacement, ligne, partagee)
		}
	}
	for cle, val := range v {
		if lire(cle) == "" {
			if err := poser(cle, val); err != nil {
				return err
			}
		}
	}
	return nil
}

// surBase : la même connexion, sur une autre base du même serveur.
func surBase(dsn, base string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return "", errors.New("connexion du rôle de déplacement illisible")
	}
	u.Path = "/" + base
	return u.String(), nil
}

// fermeEnProduction : tant que le retour d'un espace n'a pas réussi pour de vrai en préproduction avec les comptes de production, l'outil ne lit que
// (comparer, exporter). Il a échoué le 02/01/2027. À retirer dans la livraison qui porte cette preuve, pas avant.
func fermeEnProduction(cmd string, environnements ...string) error {
	if cmd == "comparer" || cmd == "exporter" {
		return nil
	}
	for _, e := range environnements {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(e)), "prod") {
			return errors.New("fermé en production : le retour d'un espace n'y est pas encore prouvé (fiche 128)")
		}
	}
	return nil
}
