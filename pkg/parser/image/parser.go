package image

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/parser"
	"github.com/readium/go-toolkit/pkg/pub"
)

// ErrNoBitmap is returned by [ImageParser.Parse], and wrapped by the streamer,
// when an asset it accepts holds no bitmap. Test for it with [errors.Is].
var ErrNoBitmap = errors.New("no bitmap found in the publication")

// Parses an image–based Publication from an unstructured archive format containing bitmap files, such as CBZ or a simple ZIP.
// It can also work for a standalone bitmap file.
type ImageParser struct{}

func NewParser() ImageParser {
	return ImageParser{}
}

// isBitmap reports whether the link is a bitmap. Fetchers leave the media type
// of a file of no or an unknown extension nil, and such a file is no bitmap.
func isBitmap(link manifest.Link) bool {
	return link.MediaType != nil && link.MediaType.IsBitmap()
}

// Parse implements PublicationParser
func (p ImageParser) Parse(ctx context.Context, asset asset.PublicationAsset, fetcher fetcher.Fetcher) (*pub.Builder, error) {
	links, err := fetcher.Links(ctx)
	if err != nil {
		return nil, err
	}
	if !p.accepts(ctx, asset, links) {
		return nil, nil
	}

	readingOrder := make(manifest.LinkList, 0, len(links))
	paths := make([]string, 0, len(links))
	for _, link := range links {
		u := link.URL(nil, nil)
		if u == nil {
			continue
		}
		path := u.Path()

		// Filter out all irrelevant files
		if extensions.IsHiddenOrThumbs(path) || !isBitmap(link) {
			continue
		}
		readingOrder = append(readingOrder, link)
		paths = append(paths, path)
	}

	if len(readingOrder) == 0 {
		return nil, ErrNoBitmap
	}

	// Sort in natural order of the decoded paths, so that "2.png" comes before
	// "10.png". Each path is taken once, rather than at every comparison.
	extensions.SortByPath(readingOrder, paths)

	// Try to figure out the publication's title
	title := parser.GuessPublicationTitleFromLinks(links)
	if title == "" {
		title = asset.Name()
	}

	// First valid resource is the cover.
	readingOrder[0].Rels = []string{"cover"}

	manifest := manifest.Manifest{
		Context: manifest.Strings{manifest.WebpubManifestContext},
		Metadata: manifest.Metadata{
			LocalizedTitle: manifest.NewLocalizedStringFromString(title),
			ConformsTo:     manifest.Profiles{manifest.ProfileDivina},
		},
		ReadingOrder: readingOrder,
	}

	builder := pub.NewServicesBuilder(map[pub.ServiceName]pub.ServiceFactory{
		pub.PositionsService_Name: pub.PerResourcePositionsServiceFactory(mediatype.MustNewOfString("image/*")),
	})
	return pub.NewBuilder(manifest, fetcher, builder), nil
}

var allowed_extensions_image = map[string]struct{}{"acbf": {}, "xml": {}, "txt": {}, "json": {}}

func (p ImageParser) accepts(ctx context.Context, asset asset.PublicationAsset, links manifest.LinkList) bool {
	if asset.MediaType(ctx).Equal(&mediatype.CBZ) || asset.MediaType(ctx).Equal(&mediatype.CBR) {
		return true
	}
	for _, link := range links {
		u := link.URL(nil, nil)
		if u == nil {
			continue
		}
		path := u.Path()

		if extensions.IsHiddenOrThumbs(path) {
			continue
		}
		if isBitmap(link) {
			continue
		}
		fext := strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
		if _, contains := allowed_extensions_image[fext]; !contains {
			return false
		}
	}
	return true
}
