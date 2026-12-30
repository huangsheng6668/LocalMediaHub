package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/localmediahub/server/internal/models"
)

func TestScannerIndexQueriesShareOneWalkAndKeepDirectoryOrder(t *testing.T) {
	root := t.TempDir()
	roots := []string{root}
	s := NewScanner(nil, nil, nil)
	defer s.Shutdown()
	walks := 0
	s.walk = func(context.Context, []string) (scanIndex, error) {
		walks++
		// Restored or case-folded directory entries can be out of name order.
		return buildScanIndex([]models.MediaFile{
			{Path: filepath.Join(root, "z.mp4"), Name: "z.mp4", MediaType: "video"},
			{Path: filepath.Join(root, "a.mp4"), Name: "a.mp4", MediaType: "video"},
		}, nil), nil
	}
	files, err := s.GetCachedByDir(t.Context(), roots, root)
	require.NoError(t, err)
	require.Equal(t, "a.mp4", files[0].Name)
	files[0].Name = "modified"
	files, err = s.GetCachedByDir(t.Context(), roots, root)
	require.NoError(t, err)
	require.Equal(t, "a.mp4", files[0].Name)
	unknown, err := s.GetCachedByType(t.Context(), roots, "unknown")
	require.NoError(t, err)
	require.Equal(t, []models.MediaFile{}, unknown)
	summary, err := s.GetDashboard(t.Context(), roots)
	require.NoError(t, err)
	require.Equal(t, 2, summary.Videos)
	require.Equal(t, 1, walks)
}
