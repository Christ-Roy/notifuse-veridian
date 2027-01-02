# 138 · Espace suspendu : rien ne part (02/01/2027)

**Pourquoi.** Un espace suspendu (facturation, organisation, décision) n'envoie rien. Les routes d'envoi répondaient déjà non ; le moteur suit la même règle
pour ce qui était en file ou déjà lancé.

- Première porte de la chaîne d'envoi (`queue/veridian_suspension_gate.go`), séquences, campagnes et mails de service compris.
- État lu par `internal/veridian/suspension` dans `veridian_plan.status`, gardé 15 s. Illisible : on attend, rien ne part.
- La file attend (`workspace_suspended`, visible dans `queue.explain`) : aucune entrée perdue, aucun essai usé. Après `resume`, reprise en moins de
  deux minutes.
- **Ce n'est pas un verrou contre le propriétaire du geste** : un espace repris envoie de nouveau.

**Épreuve** : `scripts/e2e/suspension.py`, préproduction, avec un témoin.
