package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVeridianCorbeilleCampagne(t *testing.T) {
	t.Cleanup(func() { SetVeridianCorbeilleCampagne(nil) })
	SetVeridianCorbeilleCampagne(nil)
	require.NoError(t, veridianJeterCampagne(context.Background(), "ws", "b"), "sans corbeille branchée, la suppression se fait comme avant")

	var vu string
	SetVeridianCorbeilleCampagne(func(_ context.Context, ws, id string) error { vu = ws + "/" + id; return nil })
	require.NoError(t, veridianJeterCampagne(context.Background(), "ws", "b"))
	require.Equal(t, "ws/b", vu)

	SetVeridianCorbeilleCampagne(func(context.Context, string, string) error { return errors.New("panne") })
	require.ErrorContains(t, veridianJeterCampagne(context.Background(), "ws", "b"), "panne")
}
