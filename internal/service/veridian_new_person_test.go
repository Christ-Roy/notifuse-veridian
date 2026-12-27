package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

func TestVeridianNewPerson_EnFrancais(t *testing.T) {
	hub := "hub-1"
	u := veridianNewPerson("cliente@example.test", &hub)
	assert.Equal(t, "fr", u.Language)
	assert.True(t, domain.IsSupportedUILanguage(u.Language), "sinon le dépôt repose l'anglais")
	assert.Equal(t, domain.UserTypeUser, u.Type)
	assert.Equal(t, "cliente@example.test", u.Email)
	assert.Equal(t, &hub, u.HubUserID)
	assert.NotEmpty(t, u.ID)
	assert.False(t, u.CreatedAt.IsZero())
}

// Une création qui contourne la fabrique repart en anglais sans qu'aucun autre test ne le voie.
func TestVeridianNewPerson_SeuleFabriqueDesFichiersVeridian(t *testing.T) {
	files, err := filepath.Glob("veridian_*.go")
	require.NoError(t, err)
	require.Greater(t, len(files), 20)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "veridian_new_person.go" {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		for i, line := range strings.Split(string(src), "\n") {
			if strings.Contains(line, "= &domain.User{") {
				t.Errorf("%s:%d crée un compte sans veridianNewPerson", f, i+1)
			}
		}
	}
}
