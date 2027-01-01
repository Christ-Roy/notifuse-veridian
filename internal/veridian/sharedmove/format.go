package sharedmove

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Format : version du fichier d'archive. Un fichier = une suite de lignes JSON, une par enregistrement :
//
//	entete    : format, espace, source, version du schéma
//	table     : nom, colonnes (nom et type PostgreSQL), clé, nombre de lignes annoncé
//	ligne     : v = tableau des valeurs en TEXTE tel que PostgreSQL les écrit, null pour NULL (jamais de chaîne vide pour NULL)
//	fin       : nombre de lignes et empreinte SHA-256 de la table (chaque ligne hachée avec son saut de ligne)
//	manifeste : version, et pour chaque table nombre de lignes et empreinte. Dernière ligne : un fichier tronqué n'a pas de manifeste.
//
// Le type de chaque colonne est écrit dans l'en-tête de sa table : le texte se relit par le type de la colonne d'arrivée,
// sans devinette. Le fichier contient des données personnelles : 0600, chemin obligatoire, jamais dans le dépôt.
const Format = "sharedmove/1"

type entete struct {
	T       string `json:"t"`
	Format  string `json:"format"`
	Espace  string `json:"espace"`
	Source  string `json:"source"`
	Version int64  `json:"version_schema"`
	Date    string `json:"date"`
}

type colDecl struct {
	Nom   string `json:"nom"`
	Type  string `json:"type"`
	Serie bool   `json:"serie"`
}

type tableDecl struct {
	T        string    `json:"t"`
	Nom      string    `json:"nom"`
	Colonnes []colDecl `json:"colonnes"`
	Cle      []string  `json:"cle"`
	Lignes   int64     `json:"lignes"`
}

type finDecl struct {
	T         string `json:"t"`
	Table     string `json:"table"`
	Lignes    int64  `json:"lignes"`
	Empreinte string `json:"empreinte"`
}

// ManifestTable : le bilan d'une table.
type ManifestTable struct {
	Nom       string `json:"nom"`
	Lignes    int64  `json:"lignes"`
	Empreinte string `json:"empreinte"`
}

// Manifest : le bilan d'une archive, tel qu'écrit en dernière ligne.
type Manifest struct {
	T       string          `json:"t"`
	Format  string          `json:"format"`
	Espace  string          `json:"espace"`
	Source  string          `json:"source"`
	Version int64           `json:"version_schema"`
	Tables  []ManifestTable `json:"tables"`
	Lignes  int64           `json:"lignes"`
}

// Réglages de session posés dans CHAQUE transaction d'export et de restauration : dates, fuseau et intervalles s'écrivent
// et se relisent de la même façon, quelle que soit la configuration du serveur ou de la base.
var reglages = []string{
	"SET LOCAL TimeZone = 'UTC'",
	"SET LOCAL DateStyle = 'ISO, YMD'",
	"SET LOCAL IntervalStyle = 'postgres'",
}

// Suppression : ce que la restauration pose pour qu'AUCUN déclencheur ne tire pendant la copie (événements, webhooks,
// inscriptions, file de segments). `replica` désactive les déclencheurs ordinaires de la session, et ne dure que la
// transaction (SET LOCAL). Exige le droit SET sur le paramètre (voir GrantRestore). Variable pour que le test voie ce qui
// arrive sans elle (le test la vide, et doit alors voir des lignes en trop).
var Suppression = "SET LOCAL session_replication_role = 'replica'"

// ErrArchive : le fichier ne se relit pas comme une archive de ce format.
var ErrArchive = errors.New("sharedmove : archive illisible ou tronquée")

// hasher calcule l'empreinte d'une table : chaque ligne (JSON exact) suivie d'un saut de ligne.
type hasher struct{ h hash.Hash }

func newHasher() hasher { return hasher{h: sha256.New()} }

func (x hasher) add(raw []byte) {
	x.h.Write(raw)
	x.h.Write([]byte{'\n'})
}

func (x hasher) sum() string { return hex.EncodeToString(x.h.Sum(nil)) }

// CheminArchive refuse un chemin qui ne convient pas à un fichier de données personnelles : absolu, hors du dossier
// temporaire, hors de tout dépôt git. Le fichier n'existe pas encore : il est créé en 0600 par OuvrirArchive.
func CheminArchive(chemin string) (string, error) {
	if chemin == "" {
		return "", errors.New("chemin d'archive obligatoire")
	}
	abs, err := filepath.Abs(chemin)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(chemin) {
		return "", fmt.Errorf("chemin relatif refusé : %s", abs)
	}
	tmp := filepath.Clean(os.TempDir())
	if abs == tmp || strings.HasPrefix(abs, tmp+string(filepath.Separator)) {
		return "", errors.New("archive refusée dans le dossier temporaire : elle contient des données personnelles")
	}
	for d := filepath.Dir(abs); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return "", errors.New("archive refusée dans un dépôt git : elle ne doit jamais être versionnée")
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	return abs, nil
}

// OuvrirArchive crée le fichier d'archive en 0600, sans jamais écraser un fichier existant.
func OuvrirArchive(chemin string) (*os.File, error) {
	abs, err := CheminArchive(chemin)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("archive : %w", err)
	}
	return f, nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// lireLigne rend la ligne suivante sans son saut de ligne. Fin de fichier avant une ligne complète : archive tronquée.
func lireLigne(r interface {
	ReadBytes(delim byte) ([]byte, error)
}) ([]byte, error) {
	b, err := r.ReadBytes('\n')
	if err == io.EOF && len(b) == 0 {
		return nil, ErrArchive
	}
	if err != nil && err != io.EOF {
		return nil, err
	}
	return []byte(strings.TrimSuffix(string(b), "\n")), nil
}

// jsonLigne rend le JSON d'une ligne de valeurs (tableau de texte, null pour NULL), compact et stable.
func jsonLigne(vals []*string) ([]byte, error) { return json.Marshal(vals) }
