package extensions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsHiddenOrThumbs(t *testing.T) {
	hidden := []string{
		".DS_Store",
		"Book/.DS_Store",
		"Book/._001.png",
		"Book/__MACOSX/Book/._002.png",
		"__MACOSX/001.png",
		"Book/.thumbnails/001.png",
		"Thumbs.db",
		"Book/Thumbs.db",
		"Book/thumbs.db",
		`Book\._002.png`,
		`Book\__MACOSX\x.html`,
		`Book\Thumbs.db`,
	}
	for _, p := range hidden {
		assert.True(t, IsHiddenOrThumbs(p), "expected hidden: %q", p)
	}

	visible := []string{
		"001.png",
		"Book/001.png",
		"./001.png",
		"../Book/001.png",
		"__MACOSX.png",
		"__MACOSX_old/001.png",
		"Thumbs.db/001.png",
	}
	for _, p := range visible {
		assert.False(t, IsHiddenOrThumbs(p), "expected visible: %q", p)
	}
}
