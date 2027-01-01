package service

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// WithVeridianInboxSync branche la dernière relève des boîtes sur la vue des profils : chaque boîte de retour dit alors si elle est lue.
func WithVeridianInboxSync(svc domain.VeridianEmailProfileOverviewService, reader domain.VeridianInboxSyncReader) domain.VeridianEmailProfileOverviewService {
	if s, ok := svc.(*veridianEmailProfileOverviewService); ok {
		s.inboxSync = reader
	}
	return svc
}

// attachInboxReading pose l'état de lecture sur chaque boîte. Une relève illisible donne « unknown », jamais « ok », et ne fait pas échouer la vue.
func (s *veridianEmailProfileOverviewService) attachInboxReading(ctx context.Context, workspace *domain.Workspace, overview *domain.VeridianEmailProfilesOverview, now time.Time) {
	if s.inboxSync == nil {
		return
	}
	syncs, err := s.inboxSync.InboxSyncs(ctx, workspace.ID)
	if err != nil {
		s.logger.WithFields(map[string]interface{}{"workspace_id": workspace.ID, "error": err.Error()}).Warn("Failed to read inbox sync state for overview")
	}
	read := func(inbox *domain.VeridianOverviewInbox) {
		var last *domain.VeridianInboxSync
		if v, ok := syncs[inbox.IntegrationID]; ok {
			last = &v
		}
		inbox.Reading = workspace.VeridianInboxReadingOf(workspace.GetIntegrationByID(inbox.IntegrationID), last, now)
	}
	for i := range overview.Profiles {
		if overview.Profiles[i].ReturnInbox != nil {
			read(overview.Profiles[i].ReturnInbox)
		}
	}
	for i := range overview.GlobalInboxes {
		read(&overview.GlobalInboxes[i])
	}
	for i := range overview.Profiles {
		p := &overview.Profiles[i]
		if in := workspace.GetIntegrationByID(p.IntegrationID); in != nil {
			p.Replies, p.RepliesCheckedAt = domain.VeridianProfileReplies(&in.EmailProvider, p.ReturnInbox, overview.GlobalInboxes, now)
		}
	}
}
