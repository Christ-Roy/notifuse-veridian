package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVeridianCheckIDs(t *testing.T) {
	require.NoError(t, VeridianCheckIDs("relance_j0", "3f2504e0-4f89-11d3-9a0c-0305e82c3301", "A1", strings.Repeat("a", 64)))
	for _, id := range []string{"", "a b", "a;b", "a'b", `a"b`, "a$$", "a\nb", "a\n", "é", "a/*", "a.b", "a()", strings.Repeat("a", 65)} {
		require.ErrorIs(t, VeridianCheckIDs("bon", id), ErrVeridianIDFormat, "%q", id)
	}
}
