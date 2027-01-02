package mailbox

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/veridian/mailbox/dedupsql"
	"github.com/Notifuse/notifuse/internal/veridian/mxauth"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/google/uuid"
)

// Notifier est prévenu de chaque nouveau message reçu (webhook message.received, réveil du flux).
type Notifier interface {
	MessageReceived(ctx context.Context, workspaceID string, m *Message)
}

// BoxInfo décrit la boîte IMAP d'où vient un mail.
type BoxInfo struct {
	IntegrationID string
	Address       string
	ProfileID     string
	ProfileName   string
	Folder        string
	// Scope : "replies" = ne garder que les reponses et rejets de nos envois (voir scope.go).
	Scope string
	// SetScope : la portee reglee sur le profil. Seule une portee REGLEE retire le courrier deja range ; celle qu'une boite
	// personnelle prend par defaut ne vaut que pour le courrier a venir.
	SetScope string
	// Personal : la boite entiere d'une personne (IsPersonalBox). Sa portee garde aussi la reponse d'un contact sans reference.
	Personal bool
	// Owners : adresses des profils du workspace, pour ranger par adresse de réception (owner.go).
	Owners Owners
}

// Ingestor range les mails dans la boîte unifiée.
type Ingestor struct {
	store    *Store
	log      logger.Logger
	notifier Notifier
	bounces  BounceSink
	now      func() time.Time
}

// NewIngestor construit l'ingestion. notifier peut être nil.
func NewIngestor(store *Store, log logger.Logger, notifier Notifier) *Ingestor {
	return &Ingestor{store: store, log: log, notifier: notifier, now: time.Now}
}

// IngestRaw lit, classe, relie et enregistre un mail reçu. Idempotent. Retourne le message
// et inserted=false s'il était déjà là. Les journaux ne portent jamais de contenu : seulement
// des identifiants, la nature et la taille.
func (g *Ingestor) IngestRaw(ctx context.Context, ws string, box BoxInfo, ref MailboxRef, raw []byte, internalDate time.Time, truncated bool) (*Message, bool, error) {
	p, err := ParseRaw(raw)
	if err != nil {
		p = &Parsed{Subject: "(message illisible)", Headers: map[string][]string{}, Truncated: true}
	}
	if truncated {
		p.Truncated = true
	}

	// Premier passage : rebond ? (son identifiant d'origine sert à retrouver l'envoi)
	verdict := Classify(p, raw, true)

	cands := CandidateIDs(p.InReplyTo, p.References)
	if verdict.DSN != nil && verdict.DSN.OriginalMessageID != "" {
		if id := normalizeMsgID(verdict.DSN.OriginalMessageID); id != "" {
			cands = append(cands, id)
		}
	}
	storedForms := storedFormsOf(ws, cands)
	// VER-297 : l'adresse de réponse porte l'envoi (Gmail réécrit le Message-ID) ; son id complet est un sent_ref.
	storedForms = append(ReplyTokenSentRefs(ws, p.To), storedForms...)
	hits, err := g.store.FindByIDs(ctx, ws, cands, storedForms)
	if err != nil {
		return nil, false, fmt.Errorf("recherche des références: %w", err)
	}
	sent, err := g.store.FindSent(ctx, ws, storedForms)
	if err != nil {
		return nil, false, fmt.Errorf("recherche de l'envoi cité: %w", err)
	}

	link := &Link{}
	contact := ""
	profile, cited := box.ProfileID, ""
	linked := false
	switch {
	case len(hits) > 0 && hits[0].Direction == DirectionOut:
		h := hits[0]
		linked = true
		sid := h.SentRef
		if h.Link != nil && h.Link.SentMessageID != "" {
			sid = h.Link.SentMessageID
		}
		link = &Link{SentMessageID: sid, MatchType: "message_id"}
		if h.Link != nil {
			link.AutomationID, link.BroadcastID, link.NodeID = h.Link.AutomationID, h.Link.BroadcastID, h.Link.NodeID
		}
		contact = h.ContactEmail
		cited = h.ProfileID
	case len(sent) > 0:
		s := sent[0]
		linked = true
		link = &Link{SentMessageID: s.ID, AutomationID: s.AutomationID, BroadcastID: s.BroadcastID, MatchType: "message_id"}
		contact = domain.VeridianNormalizeEmail(s.ContactEmail)
		cited = s.ProfileID
	case len(hits) > 0:
		// Cite un fil connu (un message reçu plus tôt) sans que l'envoi d'origine soit retrouvé.
		linked = true
		link = &Link{MatchType: "message_id"}
		if hits[0].Link != nil {
			l := *hits[0].Link
			l.MatchType = "message_id"
			link = &l
		}
		contact = hits[0].ContactEmail
	}
	// Le profil est celui dont l'adresse a reçu le mail ; à défaut la boîte lue, à défaut l'envoi cité.
	if profile == "" {
		profile = cited
	}
	if own := box.Owners.Resolve(recipientAddrs(p), box.ProfileID, cited); own != "" {
		profile = own
	}
	if contact == "" {
		contact = domain.VeridianNormalizeEmail(p.From)
	}
	if !linked && verdict.DSN == nil && contact != "" {
		if ok, _ := g.store.ContactExists(ctx, ws, contact); ok {
			linked = true
			link = &Link{MatchType: "sender"}
		}
	}
	if !linked {
		link = nil
	}
	verdict = finalVerdict(verdict, p, raw, linked, link != nil && link.MatchType == "message_id")
	if verdict.DSN != nil && verdict.Recipient != "" && link == nil {
		// Rebond dont l'envoi d'origine n'est pas retrouvé : le contact est l'adresse en échec.
		contact = verdict.Recipient
	}

	// Boite a portee « replies » : le courrier sans lien avec un de NOS envois n'est ni stocke ni affiche.
	// Il reste dans la boite IMAP (jamais supprime) ; le repere avance, il ne sera pas relu.
	// Un rebond hors portée (boîte « replies », envoi d'origine qui n'est pas le nôtre : courrier
	// d'un salarié) n'est ni rangé ni appliqué : ce n'est pas un rebond de nos envois.
	bounce := bounceOf(verdict, link, profile)
	if !InBoxScope(box, verdict.Kind, link) {
		g.log.WithFields(map[string]interface{}{
			"workspace_id": ws, "integration_id": ref.IntegrationID, "uid": ref.UID, "kind": string(verdict.Kind),
		}).Debug("Mailbox: message outside the mailbox scope, skipped")
		return nil, false, nil
	}

	received := internalDate
	if received.IsZero() {
		received = p.Date
	}
	if received.IsZero() {
		received = g.now()
	}
	received = received.UTC()

	// Fil : cité en base, sinon racine des références, sinon objet + contact, sinon le message lui-même.
	threadID := ""
	if len(hits) > 0 {
		threadID = hits[0].ThreadID
	}
	if threadID == "" && (len(p.References) > 0 || p.InReplyTo != "") {
		threadID = DeterministicThreadID("", p.InReplyTo, p.References, contact, p.Subject)
	}
	if threadID == "" && len(sent) > 0 {
		threadID = ThreadIDFromRoot(domain.VeridianBareMessageUUID(sent[0].ID))
	}
	if threadID == "" {
		if tid, _ := g.store.FindThreadBySubject(ctx, ws, contact, p.Subject, received); tid != "" {
			threadID = tid
		}
	}
	if threadID == "" {
		threadID = DeterministicThreadID(p.MessageID, "", nil, contact, p.Subject)
	}

	text := p.Text
	if strings.TrimSpace(text) == "" {
		text = HTMLToText(p.HTML)
	}
	// Entrant de prospect (fiche 105) : la règle unique, calculée une fois à l'ingestion.
	prospect, err := g.store.ProspectOf(ctx, ws, contact, p.Subject, append(append([]string{}, p.To...), p.Cc...), linked && (link.BroadcastID != "" || link.AutomationID != ""))
	if err != nil {
		return nil, false, err
	}
	m := &Message{
		ID:           uuid.NewString(),
		Direction:    DirectionIn,
		Prospect:     &prospect,
		Kind:         verdict.Kind,
		WorkspaceID:  ws,
		ProfileID:    profile,
		Mailbox:      &ref,
		MessageID:    p.MessageID,
		InReplyTo:    p.InReplyTo,
		References:   p.References,
		ThreadID:     threadID,
		ContactEmail: contact,
		From:         p.From,
		FromName:     p.FromName,
		To:           p.To,
		Cc:           p.Cc,
		Subject:      p.Subject,
		ReceivedAt:   &received,
		OccurredAt:   received,
		Headers:      p.Headers,
		BodyText:     text,
		BodySource:   BodyReceived,
		SizeBytes:    int64(len(raw)),
		Truncated:    p.Truncated,
		Attachments:  p.Attachments,
		DSN:          verdict.DSN,
		Link:         link,
		// Port 25 : le verdict posé par le récepteur, la même garde que le repli faible de la détection de réponses (fiche 129).
		ExpediteurVerifie: expediteurVerifie(ref.IntegrationID, raw),
	}
	if !p.Date.IsZero() {
		d := p.Date.UTC()
		m.SentAt = &d
	}
	m.BodyHTMLSanitized = SanitizeHTML(p.HTML, p.CIDs)
	for i := range m.Attachments {
		m.Attachments[i].Available = m.Attachments[i].Available && len(raw) <= MaxRawBytes
	}
	if len(raw) <= MaxRawBytes {
		m.RawEML = raw
	}

	inserted, err := g.store.InsertInbound(ctx, m)
	if err != nil {
		return nil, false, err
	}
	if !inserted {
		return m, false, nil
	}
	// Copie d'un mail déjà rangé (redirection Sieve, alias) : liée à l'original, jamais supprimée.
	// Un échec ici ne perd pas le mail : le prochain passage de la lecture rattrape (SettleDuplicates).
	dupOf, err := g.store.ResolveDuplicates(ctx, ws, m.ID, FallbackDedupKey(m))
	if err != nil {
		g.log.WithFields(map[string]interface{}{"workspace_id": ws, "error": err.Error()}).Warn("Mailbox: duplicate resolution failed, will be settled on the next pass")
	}
	m.DuplicateOf = dupOf
	if dupOf == "" { // une copie (Sieve, alias) d'un rapport déjà rangé ne s'applique pas deux fois
		g.applyBounce(ctx, ws, bounce)
	}
	if m.MessageID != "" {
		if _, err := g.store.Rethread(ctx, ws, m.ThreadID, m.MessageID, ""); err != nil {
			g.log.WithFields(map[string]interface{}{"workspace_id": ws, "error": err.Error()}).Warn("Mailbox: rethread failed")
		}
	}
	g.log.WithFields(map[string]interface{}{
		"workspace_id": ws, "integration_id": ref.IntegrationID, "uid": ref.UID, "kind": string(m.Kind),
		"bytes": m.SizeBytes, "attachments": len(m.Attachments),
	}).Info("Mailbox: message ingested")
	if g.notifier != nil && m.DuplicateOf == "" && !isSieveCopy(m) {
		g.notifier.MessageReceived(ctx, ws, m)
	}
	return m, true, nil
}

// isSieveCopy : copie posée par la redirection Sieve d'un relais (l'original arrive par la boîte du relais).
func isSieveCopy(m *Message) bool {
	_, ok := m.Headers[dedupsql.SieveHeader]
	return ok
}

// storedFormsOf donne, pour chaque identifiant cité, les formes sous lesquelles
// message_history.id peut être stocké : la partie locale nue et `<workspace>_<uuid>`.
func storedFormsOf(ws string, cands []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, c := range cands {
		lp := LocalPart(c)
		add(lp)
		add(domain.VeridianReconstructStoredMessageID(ws, lp))
	}
	return out
}

// SentInput : un mail sortant à enregistrer (capture à l'envoi, ou reprise de l'historique).
type SentInput struct {
	WorkspaceID      string
	MessageHistoryID string
	ContactEmail     string
	FromAddress      string
	FromName         string
	To               []string
	Cc               []string
	Subject          string
	HTML             string
	Text             string
	InReplyTo        string
	References       []string
	ProfileID        string
	AutomationID     string
	NodeID           string
	BroadcastID      string
	SentAt           time.Time
	AttachmentNames  []Attachment
	BodySource       string
	// Raw : le message tel que le client l'a soumis (SMTP de boîte), gardé entier : pièces jointes relisibles dans « Envoyés ».
	Raw []byte
	// ThreadBySubject : reprise de l'historique, sans en-têtes de fil connus : on rattache au fil
	// existant du même contact et du même objet normalisé.
	ThreadBySubject bool
}

// RecordSent enregistre un mail sortant accepté par le relais. Idempotent sur MessageHistoryID.
func (g *Ingestor) RecordSent(ctx context.Context, in SentInput) (bool, error) {
	if in.MessageHistoryID == "" || in.WorkspaceID == "" {
		return false, fmt.Errorf("identifiant d'envoi requis")
	}
	rfc := domain.VeridianRFCMessageID(in.MessageHistoryID, in.FromAddress)
	messageID := ""
	if rfc != "" {
		messageID = "<" + rfc + ">"
	} else {
		messageID = "<" + domain.VeridianBareMessageUUID(in.MessageHistoryID) + ">"
	}
	contact := strings.ToLower(strings.TrimSpace(in.ContactEmail))
	to := in.To
	if len(to) == 0 && contact != "" {
		to = []string{contact}
	}
	text := in.Text
	if strings.TrimSpace(text) == "" {
		text = HTMLToText(in.HTML)
	}
	refs := in.References
	irt := normalizeMsgID(in.InReplyTo)
	sentAt := in.SentAt.UTC()
	hdr := map[string][]string{
		"Message-Id": {messageID},
		"From":       {formatAddr(in.FromName, in.FromAddress)},
		"To":         {strings.Join(to, ", ")},
		"Subject":    {in.Subject},
		"Date":       {sentAt.Format(time.RFC1123Z)},
	}
	if irt != "" {
		hdr["In-Reply-To"] = []string{irt}
	}
	if len(refs) > 0 {
		hdr["References"] = []string{strings.Join(refs, " ")}
	}
	threadID := DeterministicThreadID(messageID, irt, refs, contact, in.Subject)
	if in.ThreadBySubject && irt == "" && len(refs) == 0 {
		if tid, _ := g.store.FindThreadBySubject(ctx, in.WorkspaceID, contact, in.Subject, sentAt); tid != "" {
			threadID = tid
		}
	}
	m := &Message{
		ID:           uuid.NewString(),
		Direction:    DirectionOut,
		Kind:         KindSent,
		WorkspaceID:  in.WorkspaceID,
		ProfileID:    in.ProfileID,
		MessageID:    messageID,
		InReplyTo:    irt,
		References:   refs,
		ThreadID:     threadID,
		ContactEmail: contact,
		From:         strings.ToLower(in.FromAddress),
		FromName:     in.FromName,
		To:           to,
		Cc:           in.Cc,
		Subject:      in.Subject,
		SentAt:       &sentAt,
		OccurredAt:   sentAt,
		Headers:      hdr,
		BodyText:     text,
		BodySource:   in.BodySource,
		Attachments:  in.AttachmentNames,
		SentRef:      in.MessageHistoryID,
		Link: &Link{SentMessageID: in.MessageHistoryID, AutomationID: in.AutomationID, NodeID: in.NodeID,
			BroadcastID: in.BroadcastID},
	}
	if in.HTML != "" {
		m.BodyHTMLSanitized = SanitizeHTML(in.HTML, nil)
	}
	m.SizeBytes = int64(len(in.HTML) + len(in.Text))
	if len(in.Raw) > 0 && len(in.Raw) <= MaxRawBytes {
		m.RawEML, m.SizeBytes = in.Raw, int64(len(in.Raw))
	}
	inserted, err := g.store.UpsertSent(ctx, m)
	if err != nil {
		return false, err
	}
	if inserted && messageID != "" {
		if _, err := g.store.Rethread(ctx, in.WorkspaceID, m.ThreadID, messageID, in.MessageHistoryID); err != nil {
			g.log.WithFields(map[string]interface{}{"workspace_id": in.WorkspaceID, "error": err.Error()}).Warn("Mailbox: rethread failed")
		}
	}
	return inserted, nil
}

func formatAddr(name, addr string) string {
	if name == "" {
		return addr
	}
	return fmt.Sprintf("%q <%s>", name, addr)
}

// ReplyTokenSentRefs : les envois (sent_ref = <espace>_<uuid>) désignés par les adresses de réponse à jeton parmi les
// destinataires (VER-297). Gmail réécrit le Message-ID d'un envoi par le Hub ; le jeton, lui, revient toujours.
func ReplyTokenSentRefs(ws string, recipients []string) []string {
	var out []string
	for _, token := range domain.VeridianReplyTokensIn(recipients) {
		out = append(out, ws+"_"+token)
	}
	return out
}

// expediteurVerifie dit si l'expéditeur d'un mail reçu est vérifié : pour le port 25, la garde du repli faible (mxauth.FallbackAllowed) ;
// une boîte relevée par IMAP n'a pas à l'être. Source unique de ce verdict, lue à l'ingestion et persistée (V110).
func expediteurVerifie(integrationID string, raw []byte) *bool {
	v := !mxauth.IsReceived(integrationID) || mxauth.FallbackAllowed(raw)
	return &v
}
