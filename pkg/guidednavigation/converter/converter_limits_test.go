package converter

import (
	"bytes"
	"testing"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/require"
)

func TestDoLimitsDocumentSize(t *testing.T) {
	body := append([]byte("<html><body><p>"), bytes.Repeat([]byte("a"), int(MaxDocumentSize)+1024)...)
	link := manifest.Link{
		Href:      manifest.MustNewHREFFromString("huge.html", false),
		MediaType: &mediatype.HTML,
	}
	res := fetcher.NewBytesResource(link, func() []byte { return body })
	defer res.Close()

	_, err := Do(t.Context(), res, manifest.Locator{
		Href:      url.MustURLFromString("huge.html"),
		MediaType: mediatype.HTML,
	})
	require.ErrorIs(t, err, fetcher.ErrResourceTooLarge)
}
