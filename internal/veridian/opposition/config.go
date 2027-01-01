package opposition

import (
	"fmt"
	"strings"
	"time"
)

// Réglages (éteint par défaut) :
//   VERIDIAN_OPPOSITION=on                       allume la détection (sans lui : rien ne s'allume)
//   VERIDIAN_OPPOSITION_WORKSPACES=id,x*,*       espaces couverts (ids, préfixes « x* », ou « * »)
//   VERIDIAN_OPPOSITION_DEPUIS=2027-01-15        seules les réponses reçues à partir de cette date sont examinées
//                                                (aucun rattrapage des réponses passées). Obligatoire.
const (
	envMode   = "VERIDIAN_OPPOSITION"
	envSpaces = "VERIDIAN_OPPOSITION_WORKSPACES"
	envSince  = "VERIDIAN_OPPOSITION_DEPUIS"
)

// Config : périmètre de la détection.
type Config struct {
	Enabled  bool
	Exact    map[string]bool
	Prefixes []string
	All      bool
	Since    time.Time
}

// Covers dit si l'espace est dans le périmètre de la détection.
func (c Config) Covers(ws string) bool {
	if !c.Enabled {
		return false
	}
	if c.All || c.Exact[ws] {
		return true
	}
	for _, p := range c.Prefixes {
		if strings.HasPrefix(ws, p) {
			return true
		}
	}
	return false
}

// ConfigFromEnv lit les réglages. Allumé sans périmètre ou sans date de départ : erreur, et la détection reste éteinte.
func ConfigFromEnv(get func(string) string) (Config, error) {
	var c Config
	mode := strings.ToLower(strings.TrimSpace(get(envMode)))
	if mode == "" || mode == "off" {
		return c, nil
	}
	if mode != "on" {
		return c, fmt.Errorf("%s : valeur %q inconnue (on ou absent)", envMode, mode)
	}
	c.Enabled = true
	c.Exact = map[string]bool{}
	for _, id := range strings.Split(get(envSpaces), ",") {
		id = strings.TrimSpace(id)
		switch {
		case id == "":
		case id == "*":
			c.All = true
		case strings.HasSuffix(id, "*"):
			c.Prefixes = append(c.Prefixes, strings.TrimSuffix(id, "*"))
		default:
			c.Exact[id] = true
		}
	}
	if !c.All && len(c.Exact) == 0 && len(c.Prefixes) == 0 {
		c.Enabled = false
		return c, fmt.Errorf("%s=on sans %s : aucun espace couvert, la détection reste éteinte", envMode, envSpaces)
	}
	since := strings.TrimSpace(get(envSince))
	t, err := parseSince(since)
	if err != nil {
		c.Enabled = false
		return c, fmt.Errorf("%s=on sans %s valide (%v) : la détection reste éteinte", envMode, envSince, err)
	}
	c.Since = t
	return c, nil
}

func parseSince(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("vide")
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
