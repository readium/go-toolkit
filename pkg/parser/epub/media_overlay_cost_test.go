package epub

import (
	"strings"
	"testing"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaOverlayFactoryExpandsItemOnce(t *testing.T) {
	longHref := "chapter-" + strings.Repeat("a", 10_000) + ".xhtml"
	alts := make(manifest.LinkList, 200)
	for i := range alts {
		alts[i] = manifest.Link{
			Href:      manifest.MustNewHREFFromString("overlay.smil", false),
			MediaType: &mediatype.SMIL,
		}
	}
	m := manifest.Manifest{
		ReadingOrder: manifest.LinkList{{
			Href:       manifest.MustNewHREFFromString(longHref, false),
			MediaType:  &mediatype.XHTML,
			Alternates: alts,
		}},
	}
	svc := MediaOverlayFactory()(pub.NewContext(m, fetcher.EmptyFetcher{}), false)
	require.NotNil(t, svc)
	moSvc := svc.(*MediaOverlayService)
	assert.Equal(t, []string{longHref}, moSvc.guideIndexes)
	for _, alt := range m.ReadingOrder[0].Alternates {
		assert.Equal(t, m.ReadingOrder[0].Alternates[0].Href.String(), alt.Href.String())
	}
}
