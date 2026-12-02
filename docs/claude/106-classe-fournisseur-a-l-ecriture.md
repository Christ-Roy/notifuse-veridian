# 106 — Classe du fournisseur destinataire posée à l'écriture (02/12/2026, V95)

**Contexte.** La classe (`custom_string_5`) n'était remplie que si l'importeur la fournissait. Le worker la recalculait
à l'envoi, mais le stock par classe, les plafonds et le fusible lisaient le champ vide. L'invariant « classes » (6)
réparait après coup : 44 contacts « aucune classe » sur `babacargarnie1e990` (Robert, 02/12, « un workaround »).

**Règle.**
- Un trigger BEFORE INSERT/UPDATE (`veridian_classe_contact`, table `contacts`) pose la classe dans la même transaction
  que l'écriture, quel que soit le chemin (upsert, import, API, MCP, réservoir, CLI, Hub) : aucun chemin à oublier.
- Domaine connu (table de suffixes) : classe tout de suite. Une valeur vide reçoit la classe ; une classe canonique qui
  contredit une classe CERTAINE est corrigée (tracée par le journal de contact, trigger v19). Un texte libre n'est jamais touché.
- Domaine d'entreprise : `veridian_domaine_classe` le met en attente. Le worker `internal/veridian/classement` (boucle de
  l'app, 30 s, 20 domaines par espace) résout le MX avec le même classifieur que l'envoi, puis pose la classe sur les
  contacts du domaine. Une classe MX n'écrase jamais une étiquette de l'importeur.
- Le rattrapage (`Rattrapage()`, dans V95) classe les contacts existants par le même trigger (`SET email = email`).
- L'invariant 6 ne répare plus rien et ne produit plus de carte. Un écart restant est un BUG : journal d'erreur
  (`EcartsClassesMesures`).

**Source unique.** La table SQL est écrite depuis la table Go (`domain.VeridianDomainesClassesCertains`) à la migration ;
`TestParite_TableSQLEgaleTableGo` relit chaque domaine, et `TestParite_MutantGmailOublieEstVuRouge` prouve qu'une table
amputée est vue rouge. Si la table Go change, une migration suivante régénère la fonction (`CREATE OR REPLACE`).

**Portée.** Espaces workspace (une base par espace). Le classement ne touche pas la sélection d'envoi ni les presets de débit.

**Porte de sortie.** Retirer le trigger (`DROP TRIGGER`) par une migration CONTRACT, puis revenir au champ écrit par l'importeur.
