# Code source de la version servie

Application de Veridian, version modifiée de [Notifuse](https://github.com/Notifuse/notifuse), sous licence AGPL-3.0 (`LICENCE.md`, origine : `NOTICE.md`).

Construire et lancer, avec Docker et une base PostgreSQL 17 :

    docker build -t notifuse-veridian .
    docker run -p 8080:8080 -e SECRET_KEY=<clé à vous> -e DB_HOST=<hôte> -e DB_USER=<compte> -e DB_PASSWORD=<mot de passe> notifuse-veridian

Les autres réglages sont lus dans `config/config.go`. L'application ouvre son assistant d'installation au premier démarrage.

---

Veridian's application, a modified version of Notifuse, under AGPL-3.0. Build it with Docker as above; every setting is read in `config/config.go`.
