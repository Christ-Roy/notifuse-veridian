package veridian

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"sync"
)

// Executor est ce que voit une migration : la transaction du runner.
type Executor interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// Reserved : numéro de migration -> lot propriétaire. main ajoute une ligne pour attribuer un numéro
// (y compris les numéros CONTRACT). Un numéro absent d'ici est refusé à l'enregistrement.
var Reserved = map[int]string{
	63:  "L1",
	64:  "L1b",
	65:  "L2",
	66:  "L3",
	67:  "L4",
	68:  "L1c",
	69:  "L1d",
	70:  "Identite",
	71:  "Identite",
	72:  "Identite",
	73:  "Identite",
	74:  "L1d",
	75:  "Boites",
	76:  "Reserve",
	77:  "L1c",
	78:  "Actions",
	79:  "Orga",
	80:  "Boites",
	81:  "Boites",
	82:  "Roles",
	83:  "DomAuth",
	84:  "DomAuth",
	85:  "L1c",
	86:  "Activite",
	87:  "MonIA",
	88:  "Liens",
	89:  "Drafts",
	90:  "Archive",
	91:  "DraftIA",
	92:  "Classif",
	93:  "Prosp",
	94:  "Prosp",
	95:  "Classe",
	96:  "Prosp",
	97:  "MXPause",
	98:  "ArretAut",
	99:  "Journal",
	100: "Depilage",
	101: "Doublons",
	102: "PlafSeq",
	103: "Prosp",
	104: "Mortes",
	105: "Lecture",
	106: "Lecture",
	107: "Actions",  // fiche 126
	108: "Partage",  // fiche 119 ; 109 : suivi (fiche 127)
	110: "EvHub",    // fiche 129
	111: "Opposit",  // fiche 131
	112: "Recontac", // fiche 132
	113: "Recontac", // fiche 132 : date posée
	114: "Lecture",  // fiche 134 : date du premier refus de boîte (expand)
	115: "Partage",  // fiche 128 : bail, retour et résidu d'un déplacement
	116: "Refus",    // fiche 136 : empreinte d'un refus, gardée après l'effacement du contact
	117: "Corbeil",  // fiche 137 : corbeille des contacts et des campagnes
	118: "Corbeil",  // fiche 137 : la marque de restauration, portée par la ligne
	119: "RefSoc",   // fiche 139 : refus des prospects après effacement du compte
	120: "Adresse",  // fiche 139 : adresse attestée par le Hub, en empreinte
}

// Spec décrit une migration Veridian. Les listes d'instructions sont jouées dans l'ordre, dans une
// transaction, sur la base système (System) et sur chaque base workspace (Workspace).
type Spec struct {
	Number int    // numéro réservé (Reserved)
	Lot    string // lot propriétaire, doit égaler Reserved[Number]
	Name   string // nom court, pour les journaux

	System    []string
	Workspace []string

	// Pour du Go qui ne se dit pas en SQL (rétro-remplissage). Non analysables : rester additif et idempotent.
	SystemFunc    func(ctx context.Context, db Executor) error
	WorkspaceFunc func(ctx context.Context, workspaceID string, db Executor) error

	// Contract : étape destructive (DROP, SET NOT NULL, RENAME). Dispense du contrôle expand-only,
	// exige ContractOf = numéro de l'étape expand correspondante (déjà enregistrée, numéro inférieur).
	Contract   bool
	ContractOf int
}

// Registry conserve les migrations enregistrées.
type Registry struct {
	mu    sync.RWMutex
	specs map[int]Spec
}

// NewRegistry crée un registre vide (les tests en utilisent un isolé).
func NewRegistry() *Registry { return &Registry{specs: map[int]Spec{}} }

// Default est le registre du processus.
var Default = NewRegistry()

// Register enregistre dans le registre du processus ; panic si la migration est invalide
// (détecté au démarrage et par go test, jamais en production en cours de route).
func Register(s Spec) {
	if err := Default.Register(s); err != nil {
		panic("veridian migrations: " + err.Error())
	}
}

// maxLotLen : largeur de veridian_migrations.lot (runner.go).
const maxLotLen = 8

// Register valide et enregistre une migration.
func (r *Registry) Register(s Spec) error {
	owner, ok := Reserved[s.Number]
	if !ok {
		return fmt.Errorf("V%d : numéro non réservé (voir Reserved, attribué par main)", s.Number)
	}
	if s.Lot != owner {
		return fmt.Errorf("V%d appartient au lot %s, pas à %q", s.Number, owner, s.Lot)
	}
	if len(s.Lot) > maxLotLen {
		// Colonne veridian_migrations.lot : au-delà, l'application refuse de démarrer (staging, 24/11/2026, V76).
		return fmt.Errorf("V%d : lot %q trop long (%d caractères au plus)", s.Number, s.Lot, maxLotLen)
	}
	if s.Name == "" {
		return fmt.Errorf("V%d : nom vide", s.Number)
	}
	if len(s.System) == 0 && len(s.Workspace) == 0 && s.SystemFunc == nil && s.WorkspaceFunc == nil {
		return fmt.Errorf("V%d : migration vide", s.Number)
	}
	if s.Contract {
		if s.ContractOf <= 0 || s.ContractOf >= s.Number {
			return fmt.Errorf("V%d : un CONTRACT désigne l'étape expand qu'il suit (ContractOf < Number)", s.Number)
		}
	} else {
		if s.ContractOf != 0 {
			return fmt.Errorf("V%d : ContractOf sans Contract", s.Number)
		}
		for _, stmt := range append(append([]string{}, s.System...), s.Workspace...) {
			if err := CheckExpandOnly(stmt); err != nil {
				return fmt.Errorf("V%d %s : %w", s.Number, s.Name, err)
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.specs[s.Number]; dup {
		return fmt.Errorf("V%d enregistrée deux fois", s.Number)
	}
	if s.Contract {
		if _, ok := r.specs[s.ContractOf]; !ok {
			return fmt.Errorf("V%d : l'étape expand V%d n'est pas enregistrée", s.Number, s.ContractOf)
		}
	}
	r.specs[s.Number] = s
	return nil
}

// List renvoie les migrations triées par numéro.
func (r *Registry) List() []Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Spec, 0, len(r.specs))
	for _, s := range r.specs {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out
}
