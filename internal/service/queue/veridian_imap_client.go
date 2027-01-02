package queue

// Veridian fork — adapter IMAP (Lot 1 sprint cold outbound, 2026-06-15).
//
// On définit une interface NARROW (veridianIMAPClient + veridianIMAPDialer) que
// le poller consomme, et une implémentation concrète (emersionIMAPClient /
// emersionIMAPDialer) qui wrappe github.com/emersion/go-imap/v2. Conséquence :
//   - le poller est testable SANS serveur IMAP réel (on mocke l'interface).
//   - on ne mocke JAMAIS la lib elle-même (qui a une API command/promise lourde),
//     on mocke notre propre contrat minimal.
//   - go-imap/v2 reste un détail d'implémentation isolé dans ce seul fichier.
//
// Choix de la lib : même écosystème emersion que go-smtp/go-sasl déjà présents
// dans go.mod. go-imap/v2 est le client IMAP4rev2 maintenu de référence en Go.

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"sort"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/netguard"
	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// veridianIMAPDialTimeout borne la phase de connexion+login. Court par design :
// le poller ne doit JAMAIS bloquer le reste de l'app sur une boîte injoignable.
const veridianIMAPDialTimeout = 15 * time.Second

// veridianIMAPMaxBodyBytes borne la taille du corps rapatrié PAR MESSAGE via un
// FETCH partiel (SectionPartial côté serveur : le serveur tronque, on ne reçoit
// jamais plus). SANS cap, on fetch le RFC822 COMPLET — un NDR/mail géant (ou une
// boîte de retour piégée) charge des centaines de Mo en RAM × le batch, et le
// parser NDR récursif derrière amplifie. 2 MiB suffit TRÈS largement à tout ce
// dont les consumers ont besoin : les headers de matching stop-on-reply
// (In-Reply-To / References) et la structure DSN d'un NDR vivent en TÊTE de
// message. Au-delà = pièces jointes / contenu inutile pour le bounce-loop.
const veridianIMAPMaxBodyBytes = 2 * 1024 * 1024

// veridianIMAPClient est le contrat minimal dont le poller a besoin pour une
// session sur une boîte. Une instance == une connexion ouverte sur un dossier
// sélectionné. Close() doit toujours être appelé (defer).
type veridianIMAPClient interface {
	// UIDValidity du dossier sélectionné (clé d'idempotence IMAP).
	UIDValidity() uint32
	// SearchSince rend les UID des messages reçus depuis `since` (SEARCH SINCE côté
	// serveur, sans aucun corps), triés par UID croissant.
	SearchSince(ctx context.Context, since time.Time) ([]uint32, error)
	// FetchUIDs rapatrie (enveloppe + corps borné) les seuls UID demandés, triés par
	// UID croissant. 23/12/2026 : le poller filtre les UID déjà vus AVANT de les
	// rapatrier ; avant, il téléchargeait 500 corps de 7 jours à chaque cycle puis
	// filtrait, et la boîte Gmail d'un client épuisait ses 60 s à chaque fois.
	FetchUIDs(ctx context.Context, uids []uint32) ([]*domain.VeridianIMAPMessage, error)
	// Close ferme proprement la session (logout best-effort + close socket).
	Close() error
}

// veridianIMAPDialer ouvre une session sur une boîte. Abstrait pour les tests.
type veridianIMAPDialer interface {
	Dial(ctx context.Context, settings *domain.IMAPSettings) (veridianIMAPClient, error)
}

// emersionIMAPDialer est l'implémentation réelle basée sur go-imap/v2.
type emersionIMAPDialer struct{}

// newEmersionIMAPDialer crée le dialer de production.
func newEmersionIMAPDialer() veridianIMAPDialer {
	return &emersionIMAPDialer{}
}

// Dial ouvre la connexion, login, et sélectionne le dossier. Timeout court.
//
// useTLS=true => DialTLS (port 993 typique). useTLS=false => DialStartTLS
// (port 143 + STARTTLS) : on REFUSE le full-cleartext, STARTTLS est toujours
// négocié pour ne jamais transmettre les creds en clair sur le réseau.
func (d *emersionIMAPDialer) Dial(ctx context.Context, settings *domain.IMAPSettings) (veridianIMAPClient, error) {
	if settings == nil {
		return nil, fmt.Errorf("imap settings required")
	}
	if settings.Password == "" {
		return nil, fmt.Errorf("imap password not decrypted (empty)")
	}

	// Fiche 64 : l'hôte IMAP est saisi par le locataire. La garde réseau
	// partagée (pkg/netguard) refuse toute IP interne APRÈS résolution, au
	// moment de la connexion ; seuls nos relais de la liste d'exceptions
	// explicite (IMAP 993 des boîtes de rejet en Tailscale) passent.
	dialer := netguard.GuardDialer(&net.Dialer{Timeout: veridianIMAPDialTimeout}, imapDialAllowlist())
	options := &imapclient.Options{
		Dialer:    dialer,
		TLSConfig: &tls.Config{ServerName: settings.GetTLSServerName(), MinVersion: tls.VersionTLS12},
	}

	var (
		client *imapclient.Client
		err    error
	)
	if settings.UseTLS {
		client, err = imapclient.DialTLS(settings.Address(), options)
	} else {
		client, err = imapclient.DialStartTLS(settings.Address(), options)
	}
	if err != nil {
		return nil, fmt.Errorf("imap dial %s: %w", settings.Address(), err)
	}

	// À partir d'ici, toute erreur doit fermer la connexion pour ne pas fuiter.
	if err := client.Login(settings.Username, settings.Password).Wait(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("imap login %s: %w", settings.Username, err)
	}

	folder := settings.GetFolder()
	selectData, err := client.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		_ = client.Logout().Wait()
		_ = client.Close()
		return nil, fmt.Errorf("imap select %q: %w", folder, err)
	}

	return &emersionIMAPClient{
		client:      client,
		folder:      folder,
		uidValidity: selectData.UIDValidity,
	}, nil
}

// emersionIMAPClient wrappe une session go-imap/v2 ouverte sur un dossier.
type emersionIMAPClient struct {
	client      *imapclient.Client
	folder      string
	uidValidity uint32
}

func (c *emersionIMAPClient) UIDValidity() uint32 {
	return c.uidValidity
}

func (c *emersionIMAPClient) Close() error {
	// Logout best-effort puis fermeture socket. On ne remonte que l'erreur de
	// Close (la plus parlante côté ressource).
	_ = c.client.Logout().Wait()
	return c.client.Close()
}

// SearchSince fait un UID SEARCH SINCE côté serveur (le filtre porte sur INTERNALDATE).
func (c *emersionIMAPClient) SearchSince(ctx context.Context, since time.Time) ([]uint32, error) {
	searchData, err := c.client.UIDSearch(&imap.SearchCriteria{Since: since}, nil).Wait()
	if err != nil {
		return nil, fmt.Errorf("imap uid search since %s: %w", since.Format(time.RFC3339), err)
	}
	raw := searchData.AllUIDs()
	uids := make([]uint32, 0, len(raw))
	for _, u := range raw {
		uids = append(uids, uint32(u))
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	return uids, nil
}

// FetchUIDs rapatrie enveloppe et corps borné des seuls UID donnés.
func (c *emersionIMAPClient) FetchUIDs(ctx context.Context, uids []uint32) ([]*domain.VeridianIMAPMessage, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	var uidSet imap.UIDSet
	for _, u := range uids {
		uidSet.AddNum(imap.UID(u))
	}
	buffers, err := c.client.Fetch(uidSet, veridianIMAPFetchOptions()).Collect()
	if err != nil {
		return nil, fmt.Errorf("imap fetch: %w", err)
	}
	messages := make([]*domain.VeridianIMAPMessage, 0, len(buffers))
	for _, buf := range buffers {
		messages = append(messages, c.toDomainMessage(buf))
	}
	// Garantir l'ordre UID croissant en sortie (Collect ne le garantit pas).
	sort.Slice(messages, func(i, j int) bool { return messages[i].UID < messages[j].UID })
	return messages, nil
}

// veridianIMAPFetchOptions construit les options FETCH du poller : UID +
// Envelope + corps RFC822 BORNÉ à veridianIMAPMaxBodyBytes via un FETCH partiel
// (le serveur tronque, on ne rapatrie jamais plus = anti-OOM sur mail/NDR géant).
// Extrait en fonction pour rendre l'invariant de cap explicitement testable.
func veridianIMAPFetchOptions() *imap.FetchOptions {
	return &imap.FetchOptions{
		UID:      true,
		Envelope: true,
		BodySection: []*imap.FetchItemBodySection{
			{Partial: &imap.SectionPartial{Offset: 0, Size: veridianIMAPMaxBodyBytes}},
		},
	}
}

// toDomainMessage convertit un buffer go-imap en DTO domain neutre.
func (c *emersionIMAPClient) toDomainMessage(buf *imapclient.FetchMessageBuffer) *domain.VeridianIMAPMessage {
	msg := &domain.VeridianIMAPMessage{
		UID:         uint32(buf.UID),
		UIDValidity: c.uidValidity,
		Folder:      c.folder,
	}

	if env := buf.Envelope; env != nil {
		msg.MessageID = env.MessageID
		msg.Subject = env.Subject
		msg.Date = env.Date
		if len(env.InReplyTo) > 0 {
			msg.InReplyTo = env.InReplyTo[0]
		}
		if len(env.From) > 0 {
			msg.From = env.From[0].Addr()
		}
		for i := range env.To {
			if addr := env.To[i].Addr(); addr != "" {
				msg.To = append(msg.To, addr)
			}
		}
	}

	// Corps brut : première section de body fetchée.
	for _, section := range buf.BodySection {
		if len(section.Bytes) > 0 {
			msg.RawBody = section.Bytes
			break
		}
	}

	// Veridian fork (2026-10-06) : l'enveloppe IMAP ne porte pas References, que le
	// reply-detection exploite (thread ou In-Reply-To a ete reecrit par un relai). Le
	// FETCH ramene le RFC822 borne, en-tetes compris : on les lit depuis RawBody.
	msg.References = domain.VeridianReferencesFromRaw(msg.RawBody)

	return msg
}

// imapDialAllowlist donne les exceptions de la garde réseau pour la connexion
// IMAP. Variable de paquet uniquement pour que les tests joignent un faux
// serveur local explicitement autorisé ; la production ne la change jamais.
var imapDialAllowlist = netguard.DefaultAllowlist
