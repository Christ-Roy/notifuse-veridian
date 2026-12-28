# Boîte refusée par son serveur : retenue, jamais la personne (28/12/2026)

**Constat.** Le 27/12 à 22 h 50, Gmail a refusé la connexion d'une boîte d'`ilumphotos` (535). Chaque mail y a usé ses trois
essais en moins de deux heures, puis la personne est sortie de sa séquence : deux perdues, vingt et une en route. Chez
`arnaudcapitaine07`, la lecture était refusée depuis le 14/11 : personne ne le savait, ses relances continuaient.

**À l'envoi** (`internal/service/queue/veridian_mailbox_auth.go`, une ligne dans `worker.go`). Un refus 530, 534, 535, 538 ou
XOAUTH2, avant tout destinataire, concerne la boîte :
- l'essai est rendu, aucun échec n'entre dans l'historique, la raison `mailbox_auth_refused` est posée sur l'entrée de file ;
- la boîte est retenue une heure, puis un seul mail retente ; un réglage enregistré (`UpdatedAt`) la libère tout de suite ;
- une boîte retenue vaut un disjoncteur ouvert, **pas une pause** : la relance attend l'expéditeur de son premier mail, un premier
  contact prend la boîte suivante de la rotation. Au bout de 7 jours sans envoi, la règle de la fiche 65 laisse changer d'adresse ;
- en mémoire, chez le chef : après un redémarrage, un mail retente et retrouve le refus, sans perdre d'essai.

🔴 **La pause d'un profil (`veridian_paused`, fiche 54) fait changer d'adresse les relances.** Ne pas la poser pour une boîte refusée.

**Alerte.** `all-cron notifuse/boites-refusees`, chaque heure : boîte plus lue depuis 24 h, ou refusée à l'envoi. Critique à la
première fois, rappel à 7 jours, silence sinon. La règle Grafana `vrd-mail-releve-imap-en-panne` existait, au rang d'avertissement que
personne ne reçoit. Quoi faire : le client remet un mot de passe d'application ; on ne change rien à sa place (loi 8).

**Preuve.** Tests `MailboxAuth`, `BoiteRefusee`, `AuthHolds` du paquet `queue`, vus rouges par quatre sabotages (refus traité comme avant, essai non rendu, choix de boîte
aveugle, nouveau mot de passe ignoré). En vrai, en préproduction : `python3 scripts/e2e/boite-refusee.py` ; le puits refuse un
identifiant tant que `/tmp/refus/<identifiant>` existe (`deploy/k8s/valeurs-staging.yaml`).
