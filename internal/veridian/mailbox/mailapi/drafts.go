package mailapi

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox"
)

// Brouillons de réponse (fiche 84, Brique 1) : on prépare, personne n'envoie. Un brouillon part dans le dossier Drafts
// de la boîte (IMAP, Apple Mail, iPhone) ; l'envoi reste le geste humain « Relire et envoyer » (messages.reply).
// L'IA du client écrit par l'outil MCP mail_draft_reply, qui pose origin = ia.

const (
	maxDraftSubject  = 300
	maxDraftHTMLSize = maxHTMLSize
	maxDraftTextSize = maxTextSize
	draftPreview     = 4000
	draftSep         = ":"
)

// DraftView : un brouillon, tel que l'API et la console le rendent.
type DraftView struct {
	ID              string    `json:"id"`
	ProfileID       string    `json:"profile_id"`
	Origin          string    `json:"origin"`
	PreparedByAI    bool      `json:"prepared_by_ai"`
	SourceMessageID string    `json:"source_message_id,omitempty"`
	From            string    `json:"from"`
	To              []string  `json:"to"`
	Cc              []string  `json:"cc,omitempty"`
	Subject         string    `json:"subject"`
	InReplyTo       string    `json:"in_reply_to,omitempty"`
	BodyText        string    `json:"body_text"`
	HasHTML         bool      `json:"has_html"`
	CreatedAt       time.Time `json:"created_at"`
	SizeBytes       int64     `json:"size_bytes"`
}

// DraftRequest : mail.drafts.create. InReplyTo : id du message reçu. Le destinataire est toujours son contact (on ne
// répond qu'à qui nous a écrit) ; l'expéditeur est la boîte qui l'a reçu.
type DraftRequest struct {
	Workspace string
	InReplyTo string
	ProfileID string
	Subject   string
	Text      string
	HTML      string
	Origin    string
}

// draftAuth : mêmes droits que répondre (messages.reply) : écrire dans l'historique et envoyer par transactionnel.
// Lire, c'est la lecture de l'historique.
func (s *Service) draftWrite(ctx context.Context, ws string) (context.Context, error) {
	if ws == "" {
		return ctx, invalid("workspace_id requis")
	}
	ctx, _, err := s.Auth.Authorize(ctx, ws, domain.PermissionResourceMessageHistory, domain.PermissionTypeWrite)
	if err != nil {
		return ctx, err
	}
	ctx, _, err = s.Auth.Authorize(ctx, ws, domain.PermissionResourceTransactional, domain.PermissionTypeWrite)
	return ctx, err
}

// draftID : identifiant public d'un brouillon, profil et numéro de la boîte.
func draftID(profileID string, uid int64) string {
	return fmt.Sprintf("%s%s%d", profileID, draftSep, uid)
}

func parseDraftID(id string) (string, string, error) {
	i := strings.LastIndex(id, draftSep)
	if i <= 0 || i == len(id)-1 {
		return "", "", invalid("id de brouillon invalide (profil:numéro)")
	}
	return id[:i], id[i+1:], nil
}

func viewOf(r mailbox.DraftRecord) DraftView {
	v := DraftView{ID: draftID(r.ProfileID, r.UID), ProfileID: r.ProfileID, Origin: r.Origin, PreparedByAI: r.Origin == mailbox.DraftOriginIA,
		SourceMessageID: r.SourceMessageID, CreatedAt: r.InternalAt, SizeBytes: r.Size, To: []string{}}
	p, err := mailbox.ParseRaw(r.Raw)
	if err != nil {
		v.Subject = "(brouillon illisible)"
		return v
	}
	v.From = p.From
	v.To = append([]string{}, p.To...)
	v.Cc = append([]string{}, p.Cc...)
	v.Subject = p.Subject
	v.InReplyTo = p.InReplyTo
	v.HasHTML = strings.TrimSpace(p.HTML) != ""
	text := p.Text
	if len([]rune(text)) > draftPreview {
		text = string([]rune(text)[:draftPreview])
	}
	v.BodyText = text
	return v
}

// DraftCreate prépare un brouillon de réponse dans le fil du message reçu, dans le dossier Drafts de sa boîte.
func (s *Service) DraftCreate(ctx context.Context, req DraftRequest) (*DraftView, error) {
	ctx, err := s.draftWrite(ctx, req.Workspace)
	if err != nil {
		return nil, err
	}
	origin := req.Origin
	if origin == "" {
		origin = mailbox.DraftOriginHuman
	}
	if origin != mailbox.DraftOriginHuman && origin != mailbox.DraftOriginIA {
		return nil, invalid("origine inconnue %q (humain ou ia)", origin)
	}
	if req.InReplyTo == "" {
		return nil, invalid("in_reply_to_message requis : le message reçu auquel on répond")
	}
	parent, err := s.Store.Get(ctx, req.Workspace, req.InReplyTo)
	if err != nil {
		return nil, err
	}
	if parent.Direction != mailbox.DirectionIn {
		return nil, invalid("on répond à un message reçu, pas à un message envoyé")
	}
	switch parent.Kind {
	case mailbox.KindBounceHard, mailbox.KindBounceSoft, mailbox.KindDSN:
		return nil, invalid("on ne répond pas à un rebond ou à un accusé du relais")
	}
	profileID := parent.ProfileID
	if req.ProfileID != "" && req.ProfileID != profileID {
		return nil, invalid("le brouillon part de la boîte qui a reçu le message (%s)", profileID)
	}
	if profileID == "" {
		return nil, invalid("message sans boîte d'arrivée")
	}
	w, err := s.WS.GetByID(ctx, req.Workspace)
	if err != nil {
		return nil, fmt.Errorf("lecture du workspace: %w", err)
	}
	prof := w.GetIntegrationByID(profileID)
	if prof == nil || prof.Type != domain.IntegrationTypeEmail {
		return nil, invalid("boîte %q introuvable dans cet espace", profileID)
	}
	var sender *domain.EmailSender
	for i := range prof.EmailProvider.Senders {
		if prof.EmailProvider.Senders[i].IsDefault || sender == nil {
			sender = &prof.EmailProvider.Senders[i]
		}
	}
	if sender == nil {
		return nil, invalid("la boîte n'a pas d'adresse d'envoi")
	}
	to := replyAddress(parent)
	addr, err := mail.ParseAddress(to)
	if err != nil || addr.Address == "" || strings.ContainsAny(addr.Address, "\r\n") {
		return nil, invalid("destinataire invalide")
	}
	subject := strings.TrimSpace(req.Subject)
	if subject == "" {
		subject = "Re: " + strings.TrimSpace(mailbox.StripReplyPrefix(parent.Subject))
	}
	if subject == "" || len(subject) > maxDraftSubject || strings.ContainsAny(subject, "\r\n") {
		return nil, invalid("objet requis (%d caractères au plus, sur une ligne)", maxDraftSubject)
	}
	if strings.TrimSpace(req.Text) == "" && strings.TrimSpace(req.HTML) == "" {
		return nil, invalid("text ou html requis")
	}
	if len(req.HTML) > maxDraftHTMLSize || len(req.Text) > maxDraftTextSize {
		return nil, invalid("contenu trop gros")
	}
	refs := append([]string{}, parent.References...)
	if parent.MessageID != "" {
		refs = append(refs, parent.MessageID)
	}
	raw, err := mailbox.BuildDraftRaw(mailbox.DraftInput{
		FromName: sender.Name, FromAddress: sender.Email, To: []string{addr.String()}, Subject: subject,
		InReplyTo: parent.MessageID, References: refs, Date: s.now(), Text: req.Text, HTML: req.HTML, Origin: origin,
	})
	if err != nil {
		return nil, err
	}
	uid, err := s.Store.DraftAppendMeta(ctx, req.Workspace, profileID, raw, []string{`\Draft`, `\Seen`}, s.now(),
		mailbox.DraftMeta{Origin: origin, SourceMessageID: parent.ID})
	if err != nil {
		return nil, err
	}
	v := draftView(profileID, uid, origin, parent.ID, s.now(), raw)
	return &v, nil
}

func draftView(profileID string, uid int64, origin, source string, at time.Time, raw []byte) DraftView {
	return viewOf(mailbox.DraftRecord{ProfileID: profileID, UID: uid, Origin: origin, SourceMessageID: source,
		InternalAt: at, Size: int64(len(raw)), Raw: raw})
}

// DraftList rend les brouillons de l'espace, ou d'une boîte.
func (s *Service) DraftList(ctx context.Context, ws, profileID string) ([]DraftView, error) {
	ctx, _, err := s.read(ctx, ws)
	if err != nil {
		return nil, err
	}
	recs, err := s.Store.DraftList(ctx, ws, profileID)
	if err != nil {
		return nil, err
	}
	out := make([]DraftView, 0, len(recs))
	for _, r := range recs {
		out = append(out, viewOf(r))
	}
	return out, nil
}

// DraftDelete efface un brouillon (jamais le message reçu ni l'envoi : un brouillon n'est que de l'écrit).
func (s *Service) DraftDelete(ctx context.Context, ws, id string) error {
	ctx, err := s.draftWrite(ctx, ws)
	if err != nil {
		return err
	}
	profileID, uid, err := parseDraftID(id)
	if err != nil {
		return err
	}
	return s.Store.DraftDelete(ctx, ws, profileID, uid)
}

// DraftCandidate : une réponse humaine non traitée, sans brouillon. Interest : vide pour l'instant (le score du
// classifieur y viendra ; rien n'est calculé ici).
type DraftCandidate struct {
	ID           string    `json:"id"`
	ProfileID    string    `json:"profile_id"`
	ContactEmail string    `json:"contact_email"`
	From         string    `json:"from"`
	Subject      string    `json:"subject"`
	Excerpt      string    `json:"excerpt"`
	OccurredAt   time.Time `json:"occurred_at"`
	Interest     string    `json:"interest"`
}

// DraftCandidatesResult : mail_replies_to_draft. Cases : les cas cochés pour la boîte (ou l'espace). Le classement par cas
// n'est pas fait ici : aucun classifieur ne tourne ; l'IA lit chaque réponse au regard de ces cas.
type DraftCandidatesResult struct {
	Candidates []DraftCandidate `json:"candidates"`
	Count      int              `json:"count"`
	Cases      []string         `json:"cases"`
	Classement string           `json:"classement"`
}

// DraftCandidates liste les réponses humaines à traiter qui n'ont pas encore de brouillon (boîte ou espace).
func (s *Service) DraftCandidates(ctx context.Context, ws, profileID string, limit int) (*DraftCandidatesResult, error) {
	ctx, _, err := s.read(ctx, ws)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	have, err := s.Store.DraftSourceIDs(ctx, ws)
	if err != nil {
		return nil, err
	}
	handled := false
	// Une page de plus que demandé : les brouillons déjà faits en retirent, il faut de quoi remplir.
	rows, _, err := s.Store.List(ctx, ws, mailbox.Filter{ProfileID: profileID, Kinds: []mailbox.Kind{mailbox.KindReplyHuman},
		Direction: mailbox.DirectionIn, Handled: &handled, WithText: true, Limit: limit + len(have)})
	if err != nil {
		return nil, err
	}
	out := &DraftCandidatesResult{Candidates: []DraftCandidate{}}
	for _, m := range rows {
		if have[m.ID] {
			continue
		}
		if len(out.Candidates) >= limit {
			break
		}
		ex := m.Text
		if ex == "" {
			ex = m.Preview
		}
		if len([]rune(ex)) > 600 {
			ex = string([]rune(ex)[:600])
		}
		out.Candidates = append(out.Candidates, DraftCandidate{ID: m.ID, ProfileID: m.ProfileID, ContactEmail: m.ContactEmail,
			From: m.From, Subject: m.Subject, Excerpt: ex, OccurredAt: m.OccurredAt, Interest: ""})
	}
	out.Count = len(out.Candidates)
	settings, err := s.settingsView(ctx, ws, profileID)
	if err != nil {
		return nil, err
	}
	out.Cases = settings.Settings.Cas
	out.Classement = "non fait : aucun classifieur ici. Lire chaque réponse au regard des cas cochés (voir mail_draft_instructions)."
	return out, nil
}
