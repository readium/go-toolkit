package asset

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileAssetRefusesCorruptZIP(t *testing.T) {
	dir := t.TempDir()
	badCBZ := filepath.Join(dir, "corrupt.cbz")
	require.NoError(t, os.WriteFile(badCBZ, []byte("not a valid zip"), 0o600))
	u, err := url.FromFilepath(badCBZ)
	require.NoError(t, err)

	_, err = File(u).CreateFetcher(t.Context(), Dependencies{
		ArchiveFactory: archive.NewArchiveFactory(),
	}, "")
	assert.ErrorIs(t, err, zip.ErrFormat)

	// Plain image file still falls back to FileFetcher
	imgPath := filepath.Join(dir, "cover.jpg")
	require.NoError(t, os.WriteFile(imgPath, []byte{0xff, 0xd8, 0xff, 0xe0}, 0o600))
	iu, err := url.FromFilepath(imgPath)
	require.NoError(t, err)
	f, err := File(iu).CreateFetcher(t.Context(), Dependencies{
		ArchiveFactory: archive.NewArchiveFactory(),
	}, "")
	require.NoError(t, err)
	defer f.Close()
}
