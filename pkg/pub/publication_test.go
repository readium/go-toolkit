package pub

import (
	"testing"

	"github.com/readium/go-toolkit/pkg/content/iterator"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPublicationPositionsFromManifestAndServiceGet(t *testing.T) {
	m := manifest.Manifest{
		ReadingOrder: manifest.LinkList{
			{Href: manifest.MustNewHREFFromString("p1.png", false), MediaType: &mediatype.PNG},
			{Href: manifest.MustNewHREFFromString("p2.png", false), MediaType: &mediatype.PNG},
		},
	}
	sb := NewServicesBuilder(map[ServiceName]ServiceFactory{
		PositionsService_Name:        PerResourcePositionsServiceFactory(mediatype.PNG),
		ContentService_Name:          DefaultContentServiceFactory([]iterator.ResourceContentIteratorFactory{iterator.HTMLFactory()}),
		GuidedNavigationService_Name: HTMLGuidedNavigationServiceFactory(),
	})
	for _, name := range sb.Services() {
		sb.ExposeLinks(name)
	}
	p := New(m, fetcher.EmptyFetcher{}, sb)
	defer p.Close()

	// PositionsFromManifest round-trips JSON positions properly
	fromManifest := p.PositionsFromManifest(t.Context())
	require.Len(t, fromManifest, 2)
	assert.Equal(t, p.Positions(t.Context()), fromManifest)

	// Zero Link{} does not panic in any public service
	res := p.Get(t.Context(), manifest.Link{})
	defer res.Close()
	_, rerr := res.Read(t.Context(), 0, 0)
	require.NotNil(t, rerr)
	assert.Equal(t, fetcher.CodeNotFound, rerr.Code)

	// Normal resource Get does not allocate in service checks
	chapter := manifest.Link{Href: manifest.MustNewHREFFromString("p1.png", false)}
	pubAllocs := testing.AllocsPerRun(20, func() {
		r := p.Get(t.Context(), chapter)
		r.Close()
	})
	fetAllocs := testing.AllocsPerRun(20, func() {
		r := p.Fetcher.Get(t.Context(), chapter)
		r.Close()
	})
	assert.Equal(t, fetAllocs, pubAllocs)
}
