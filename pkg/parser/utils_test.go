package parser

import (
	"testing"

	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGuessPublicationTitleFromLinks(t *testing.T) {
	u1, err := url.URLFromPath("page 1.png")
	require.NoError(t, err)
	assert.Equal(t, "", GuessPublicationTitleFromLinks(manifest.LinkList{
		{Href: manifest.NewHREF(u1)},
	}))

	uPct, err := url.URLFromPath("100%.png")
	require.NoError(t, err)
	assert.Equal(t, "", GuessPublicationTitleFromLinks(manifest.LinkList{
		{Href: manifest.NewHREF(uPct)},
	}))

	uDir1, err := url.URLFromPath("My Comic/01.png")
	require.NoError(t, err)
	uDir2, err := url.URLFromPath("My Comic/02.png")
	require.NoError(t, err)
	assert.Equal(t, "My Comic", GuessPublicationTitleFromLinks(manifest.LinkList{
		{Href: manifest.NewHREF(uDir1)},
		{Href: manifest.NewHREF(uDir2)},
	}))
}
