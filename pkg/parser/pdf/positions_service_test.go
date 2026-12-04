package pdf

import (
	"bytes"
	"context"
	"testing"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type singleResourceFetcher struct {
	fetcher.EmptyFetcher
	data []byte
}

func (f singleResourceFetcher) Get(_ context.Context, link manifest.Link) fetcher.Resource {
	return fetcher.NewBytesResource(link, func() []byte { return f.data })
}

func TestPositionsBoundedAndGroupedByReadingOrder(t *testing.T) {
	pdfBytes := bytes.Repeat([]byte("x"), 300)
	pdfLink := manifest.Link{
		Href:      manifest.MustNewHREFFromString("doc.pdf", false),
		MediaType: &mediatype.PDF,
	}
	hugePages := uint(50_000_000)
	m := manifest.Manifest{
		Metadata: manifest.Metadata{
			NumberOfPages: &hugePages,
		},
		ReadingOrder: manifest.LinkList{pdfLink},
		TableOfContents: manifest.LinkList{
			{Href: manifest.MustNewHREFFromString("./doc.pdf#page=3", false), Title: "Chapter 3"},
			{Href: manifest.MustNewHREFFromString("doc.pdf#page=3", false), Title: "Duplicate"},
		},
	}

	svc := PositionsServiceFactory()(pub.NewContext(m, singleResourceFetcher{data: pdfBytes}), true).(pub.PositionsService)
	byOrder := svc.PositionsByReadingOrder(t.Context())
	require.Len(t, byOrder, 1, "one list for the single PDF reading-order item")
	require.Len(t, byOrder[0], 300, "bounded by PDF byte length")
	assert.Equal(t, "Chapter 3", byOrder[0][2].Title)

	flat := svc.Positions(t.Context())
	require.Len(t, flat, 300)
	flat[0].Title = "mutated"
	assert.Equal(t, "", svc.Positions(t.Context())[0].Title, "Positions returns a copy")
}
