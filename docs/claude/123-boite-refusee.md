# Échec d'envoi de notre côté : jamais l'essai d'une personne (28/12/2026)

**Constat.** Le 27/12 à 22 h 50, Gmail a refusé la connexion d'une boîte d'`ilumphotos` (535). Chaque mail y a usé ses trois
essais en moins de deux heures, puis la personne est sortie de sa séquence : deux perdues, vingt et une en route. Chez
`arnaudcapitaine07`, la lecture était refusée depuis le 14/11 : personne ne le savait, ses relances continuaient.

**La règle.** Seule une réponse du serveur sur le destinataire ou le message (`RCPT TO`, contenu) use un essai. Tout ce qui échoue
avant est de notre côté : l'essai est rendu, rien n'entre comme échec dans l'historique, la raison est posée sur la file.
Sur 90 jours : 691 personnes perdues chez `arnaudcapitaine07` (535, du 16 au 20/11), 2 chez `ilumphotos`, 25 chez `animalsd` (nom du
serveur introuvable, 06/11).

| Échec | Ce que fait Mail |
|---|---|
| mot de passe refusé (530, 534, 535, 538, XOAUTH2) | boîte retenue une heure, `mailbox_auth_refused` |
| nom introuvable, connexion refusée ou expirée, TLS, accueil, expéditeur refusé | nouvelle tentative après une minute, `send_error` ; le disjoncteur espace |
| notre base illisible au moment du rendu | nouvelle tentative après cinq minutes, `render_failed` |
| coupure pendant `RCPT TO` ou `DATA` | l'essai compte : une coupure due à UN destinataire ne se rejoue pas sans fin |

Hors portée : l'envoi Gmail par le Hub (fiche 112) et les fournisseurs HTTP (aucun en service) comptent encore leurs essais.

**Boîte retenue** (`internal/service/queue/veridian_mailbox_auth.go`, une ligne dans `worker.go`) :
- la boîte est retenue une heure, puis un seul mail retente ; un réglage enregistré (`UpdatedAt`) la libère tout de suite ;
- une boîte retenue vaut un disjoncteur ouvert, **pas une pause** : la relance attend l'expéditeur de son premier mail, un premier
  contact prend la boîte suivante de la rotation. Au bout de 7 jours sans envoi, la règle de la fiche 65 laisse changer d'adresse ;
- en mémoire, chez le chef : après un redémarrage, un mail retente et retrouve le refus, sans perdre d'essai.

🔴 **La pause d'un profil (`veridian_paused`, fiche 54) fait changer d'adresse les relances.** Ne pas la poser pour une boîte refusée.

**Rattrapage des réponses** (`queue/veridian_imap_catchup.go`). La détection qui sort une personne de sa séquence ne cherchait que 7 jours
en arrière : après une panne de six semaines, les réponses de la panne n'arrêtaient aucune relance. Elle remonte maintenant jusqu'au
dernier message traité avant ces 7 jours, moins un jour, 120 jours au plus.

**Arrêt sur réponse RANGÉE** (`internal/veridian/replystop`). Chaque minute, la copie meneuse cherche les réponses humaines de la boîte
unifiée, arrivées après notre premier envoi de prospection, sans signal « a répondu », et pose ce signal par `RecordStoredReply` : la
personne sort de ses séquences, et la garde finale de la file écarte un mail déjà en attente. Le jour de lecture ne compte plus. Un mail
reçu sur le port 25 et relié par le seul expéditeur est ignoré (un From se forge). Trouvé à l'écriture : 2 personnes de greenbeamcraft,
réponses de novembre rangées après coup, dont une encore dans sa séquence.

**Alerte.** `all-cron notifuse/boites-refusees`, chaque heure : boîte plus lue depuis 24 h, ou refusée à l'envoi, ou serveur muet. Critique à la
première fois, rappel à 7 jours, silence sinon. La règle Grafana `vrd-mail-releve-imap-en-panne` existait, au rang d'avertissement que
personne ne reçoit. Quoi faire : le client remet un mot de passe d'application ; on ne change rien à sa place (loi 8).

**Preuve.** Tests `MailboxAuth`, `BoiteRefusee`, `AuthHolds` du paquet `queue`, vus rouges par quatre sabotages (refus traité comme avant, essai non rendu, choix de boîte
aveugle, nouveau mot de passe ignoré). En vrai, en préproduction : `python3 scripts/e2e/boite-refusee.py` ; le puits refuse un
identifiant tant que `/tmp/refus/<identifiant>` existe (`deploy/k8s/valeurs-staging.yaml`). `scripts/e2e/relache-retenue.py` éprouve
l'outil qui retient et relâche à la main (`all-cron/notifuse/retenue-ilumphotos.sh`) : ni rafale, ni double.

**L'épreuve bloque la promotion** (28/12/2026, `scripts/ci/epreuve_envoi.py`). Une version qui touche à l'envoi attend, avant « Deploy
prod », que le bastion l'ait mise face à un vrai 535 en préproduction (tâche all-cron `notifuse/epreuve-envoi`, environ 20 minutes). Le
verdict est un statut GitHub `epreuve-envoi` sur le commit : la CI d'un dépôt public n'a aucun accès au cluster. Rouge, ou aucun verdict en
45 minutes : pas de production. Passer outre, à la main : `workflow_dispatch` avec `sans_epreuve=true`.
