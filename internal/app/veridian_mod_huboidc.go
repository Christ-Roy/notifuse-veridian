package app

// Capacité « connexion par le Hub, OIDC » (VER-275, fiche 108) : client OpenID Connect de l'émetteur du Hub.
// L'import vide suffit, le module s'enregistre à l'init et ne sert rien tant que son client n'est pas configuré.
import _ "github.com/Notifuse/notifuse/internal/veridian/huboidc"
