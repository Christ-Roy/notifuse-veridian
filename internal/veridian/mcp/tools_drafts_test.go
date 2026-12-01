package mcp

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Épreuves des outils de brouillon (fiche 84). Un outil de brouillon ne peut jamais envoyer ; l'origine est posée par l'outil ;
// les consignes sont en lecture seule.

func TestDraftTools_AucunEnvoi(t *testing.T) {
	envoi := regexp.MustCompile(`(?i)messages\.(send|reply)|/send|transactional|broadcasts\.|queue\.|emailProfiles\.`)
	for _, tl := range draftTools {
		assert.False(t, envoi.MatchString(tl.Path), "%s : %s envoie", tl.Name, tl.Path)
		assert.False(t, tl.Destructive, "%s : un brouillon ne détruit ni n'envoie", tl.Name)
	}
	require.Len(t, draftTools, 4)
}

func TestDraftReply_OriginIAPosee(t *testing.T) {
	tl, ok := findTool("mail_draft_reply")
	require.True(t, ok)
	args := map[string]any{"in_reply_to_message": "m1", "text": "Bonjour", "origin": "humain"}
	q, body, err := tl.request(args, "ws1")
	require.NoError(t, err)
	assert.Nil(t, q)
	var sent map[string]any
	require.NoError(t, json.Unmarshal(body, &sent))
	assert.Equal(t, "ia", sent["origin"], "un brouillon écrit par l'outil porte toujours l'origine ia")
	assert.Equal(t, "ws1", sent["workspace_id"])
	assert.Equal(t, "m1", sent["in_reply_to_message"])
}

func TestDraftReply_ExigeLeTexteEtLeMessage(t *testing.T) {
	tl, _ := findTool("mail_draft_reply")
	_, _, err := tl.request(map[string]any{"text": "x"}, "ws1")
	assert.Error(t, err)
	_, _, err = tl.request(map[string]any{"in_reply_to_message": "m1"}, "ws1")
	assert.Error(t, err)
}

func TestDraftInstructions_LectureSeule(t *testing.T) {
	tl, _ := findTool("mail_draft_instructions")
	assert.False(t, tl.Write)
	assert.Equal(t, "GET", tl.Method)
	assert.True(t, strings.HasPrefix(tl.Path, "/api/veridian/mail.drafts.settings.get"))
}

func TestCompactDrafts_RetireLaTaille(t *testing.T) {
	out := compactDrafts([]byte(`{"drafts":[{"id":"p:1","size_bytes":9,"body_text":"ok"}],"count":1}`))
	assert.JSONEq(t, `{"drafts":[{"id":"p:1","body_text":"ok"}],"count":1}`, string(out))
}
