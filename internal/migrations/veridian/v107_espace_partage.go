package veridian

// V107 (01/01/2027, fiche 119) : les espaces qui vivent dans la base partagée. Un espace absent a sa base à lui. Même texte que
// sharedspace.Statements (ce paquet ne peut pas l'importer, un test compare les deux).
func init() {
	Register(Spec{Number: 107, Lot: "Partage", Name: "espace_partage", System: []string{`CREATE TABLE IF NOT EXISTS veridian_espace_partage (
	workspace_id TEXT PRIMARY KEY,
	etat         TEXT NOT NULL DEFAULT 'actif' CHECK (etat IN ('actif', 'efface')),
	depuis       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	efface_le    TIMESTAMPTZ NULL,
	vide_le      TIMESTAMPTZ NULL
)`}})
}
