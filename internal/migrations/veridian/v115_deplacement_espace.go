package veridian

// V115 (02/01/2027, fiche 128) : les tables de l'outil de déplacement, dans la base système : bail d'un gel, état d'un retour, lignes restées
// dans la base partagée après un retour. L'application les lit AUSSI sans l'outil : la suppression d'un espace (sharedspace.Erase) et
// l'entretien de chaque minute. Sans elles, dès que la base partagée est branchée, plus aucun espace ne se supprime. Même texte que
// sharedmove.BailStatements et RetourStatements (ce paquet ne peut pas les importer, un test compare). Expand seulement.
func init() {
	Register(Spec{Number: 115, Lot: "Partage", Name: "deplacement_espace", System: []string{`CREATE TABLE IF NOT EXISTS veridian_espace_bail (
	workspace_id TEXT PRIMARY KEY,
	base         TEXT NOT NULL,
	outil        TEXT NOT NULL,
	echeance     TIMESTAMPTZ NOT NULL
)`, `CREATE TABLE IF NOT EXISTS veridian_espace_retour (
	workspace_id TEXT PRIMARY KEY,
	etape        TEXT NOT NULL CHECK (etape IN ('gele', 'copiee', 'archivee', 'canonique')),
	base_temp    TEXT NOT NULL,
	base_archive TEXT NOT NULL DEFAULT '',
	gel_outil    TEXT NOT NULL,
	lignes       BIGINT NOT NULL DEFAULT 0,
	depuis       TIMESTAMPTZ NOT NULL DEFAULT now()
)`, `CREATE TABLE IF NOT EXISTS veridian_espace_residu (
	workspace_id TEXT PRIMARY KEY,
	lignes       BIGINT NOT NULL DEFAULT 0,
	depuis       TIMESTAMPTZ NOT NULL DEFAULT now()
)`}})
}
