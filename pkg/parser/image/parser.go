package image

import (
	"context"
	"errors"
	"math"
	"path"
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

var allowed_extensions_image = map[string]struct{}{"acbf": {}, "xml": {}, "txt": {}, "json": {}}

func parseComicInfoFromLink(ctx context.Context, f fetcher.Fetcher, link *manifest.Link) *ComicInfo {
	if link == nil {
		return nil
	}
	res := f.Get(ctx, *link)
	if res == nil {
		return nil
	}
	defer res.Close()
	data, rerr := fetcher.ReadResourceUpTo(ctx, res, manifest.MaxManifestSize)
	if rerr != nil {
		return nil
	}
	ci, err := ParseComicInfo(data)
	if err != nil {
		return nil
	}
	return ci
}

// Parse implements PublicationParser
func (p ImageParser) Parse(ctx context.Context, asset asset.PublicationAsset, f fetcher.Fetcher) (*pub.Builder, error) {
	links, err := f.Links(ctx)
	if err != nil {
		return nil, err
	}

	mt := asset.MediaType(ctx)
	isKnownComic := mt.Equal(&mediatype.CBZ) || mt.Equal(&mediatype.CBR)

	var readingOrder manifest.LinkList
	var paths []string
	if isKnownComic {
		readingOrder = make(manifest.LinkList, 0, len(links))
		paths = make([]string, 0, len(links))
	}

	var comicInfoLink *manifest.Link
	comicInfoDepth := -1

	// Single pass over links: validate non-CBZ/CBR containers, collect bitmap
	// reading-order entries, and locate the shallowest ComicInfo.xml.
	for i := range links {
		link := links[i]
		u := link.URL(nil, nil)
		if u == nil {
			continue
		}
		lp := u.Path()
		if extensions.IsHiddenOrThumbs(lp) {
			continue
		}
		if isBitmap(link) {
			readingOrder = append(readingOrder, link)
			paths = append(paths, lp)
			continue
		}
		if !isKnownComic {
			fext := strings.TrimPrefix(strings.ToLower(path.Ext(lp)), ".")
			if _, ok := allowed_extensions_image[fext]; !ok {
				return nil, nil
			}
		}
		if strings.EqualFold(path.Base(lp), "comicinfo.xml") {
			depth := strings.Count(strings.TrimPrefix(lp, "/"), "/")
			if comicInfoLink == nil || depth < comicInfoDepth {
				comicInfoLink = &links[i]
				comicInfoDepth = depth
			}
		}
	}

	if len(readingOrder) == 0 {
		return nil, ErrNoBitmap
	}

	// Sort in natural order of the decoded paths, so that "2.png" comes before
	// "10.png". Each path is taken once, rather than at every comparison.
	extensions.SortByPath(readingOrder, paths)

	comicInfo := parseComicInfoFromLink(ctx, f, comicInfoLink)

	var metadata manifest.Metadata
	if comicInfo != nil {
		metadata = comicInfo.ToMetadata()
	}
	if metadata.Title() == "" {
		// Try to figure out the publication's title
		title := parser.GuessPublicationTitleFromLinks(links)
		if title == "" {
			title = asset.Name()
		}
		metadata.LocalizedTitle = manifest.NewLocalizedStringFromString(title)
	}
	metadata.ConformsTo = manifest.Profiles{manifest.ProfileDivina}
	metadata.Layout = manifest.LayoutFixed

	// Set cover from ComicInfo.xml FrontCover if declared, otherwise fall back
	// to the first valid resource in readingOrder.
	var coverIndex int
	if coverPage := comicInfo.FirstPageWithType(PageTypeFrontCover); coverPage != nil && coverPage.Image >= 0 && coverPage.Image < len(readingOrder) {
		coverIndex = coverPage.Image
		readingOrder[coverIndex].Rels = append(readingOrder[coverIndex].Rels, "cover")
	} else {
		readingOrder[0].Rels = append(readingOrder[0].Rels, "cover")
	}

	// Set story start rel if declared in ComicInfo.xml and distinct from cover.
	if storyPage := comicInfo.FirstPageWithType(PageTypeStory); storyPage != nil && storyPage.Image >= 0 && storyPage.Image < len(readingOrder) && storyPage.Image != coverIndex {
		readingOrder[storyPage.Image].Rels = append(readingOrder[storyPage.Image].Rels, "start")
	}

	// Apply per-page spreads, dimensions, sizes, and bookmarks from <Pages>.
	var toc manifest.LinkList
	if comicInfo != nil {
		for _, pageInfo := range comicInfo.Pages {
			if pageInfo.Image < 0 || pageInfo.Image >= len(readingOrder) {
				continue
			}
			link := &readingOrder[pageInfo.Image]
			if pageInfo.DoublePage != nil && *pageInfo.DoublePage {
				if link.Properties == nil {
					link.Properties = make(manifest.Properties)
				}
				link.Properties["page"] = string(manifest.PageCenter)
			}
			if pageInfo.ImageWidth != nil && *pageInfo.ImageWidth > 0 {
				link.Width = uint(*pageInfo.ImageWidth)
			}
			if pageInfo.ImageHeight != nil && *pageInfo.ImageHeight > 0 {
				link.Height = uint(*pageInfo.ImageHeight)
			}
			if pageInfo.ImageSize != nil && *pageInfo.ImageSize > 0 && *pageInfo.ImageSize <= math.MaxInt64 {
				link.Size = uint(*pageInfo.ImageSize)
			}
			if pageInfo.Bookmark != "" {
				toc = append(toc, manifest.Link{
					Href:  link.Href,
					Title: pageInfo.Bookmark,
				})
			}
		}
	}

	m := manifest.Manifest{
		Context:         manifest.Strings{manifest.WebpubManifestContext},
		Metadata:        metadata,
		ReadingOrder:    readingOrder,
		TableOfContents: toc,
	}

	builder := pub.NewServicesBuilder(map[pub.ServiceName]pub.ServiceFactory{
		pub.PositionsService_Name: pub.PerResourcePositionsServiceFactory(mediatype.MustNewOfString("image/*")),
	})
	return pub.NewBuilder(m, f, builder), nil
}
