package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVeridianCheckAPIKeyDays(t *testing.T) {
	for _, d := range []int{1, 60, VeridianAPIKeyMaxDays} {
		assert.NoError(t, VeridianCheckAPIKeyDays(d), d)
	}
	for _, d := range []int{-60, -1, 0, VeridianAPIKeyMaxDays + 1} {
		assert.Error(t, VeridianCheckAPIKeyDays(d), d)
	}
}
