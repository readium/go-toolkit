package epub

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
)

// VocabularyOMF is the vocabulary of the Open Manga Format, as its packages
// declare it: prefix="omf: http://openmangaformat.org/schema/1.0".
const VocabularyOMF = "http://openmangaformat.org/schema/1.0#"

// comicPage is an item of the reading order of an EPUB being converted into
// a Divina, with the image it displays once it is found.
type comicPage struct {
	link  manifest.Link  // The item of the reading order.
	image *manifest.Link // The image the item displays, if it was found.
	// blank is the size of the page when it displays nothing at all, and an
	// image is generated in its place.
	blank viewport
	// skip is set for the navigation document when it has no image: the
	// table of contents of the manifest already holds its content.
	skip bool
}

// resolved reports whether the page's image is known, or it needs none.
func (p comicPage) resolved() bool {
	return p.image != nil || p.skip || p.blank.valid()
}

// adjustManifestForComics converts the manifest of an EPUB which is a comic
// into one conforming to the Divina profile: each item of the reading order
// is replaced by the image it displays, the original document becoming an
// alternate of the image. A publication that can't be converted whole is
// left as a regular EPUB. Only the cancellation of ctx is returned as an
// error. The fetcher returned serves the images generated for blank pages,
// if there are any, and is f otherwise.
func adjustManifestForComics(ctx context.Context, f fetcher.Fetcher, packageDocument *PackageDocument, finalManifest *manifest.Manifest, level DivinaSniffingLevel) (fetcher.Fetcher, bool, error) {
	if level == DivinaSniffingLevelNone {
		// We don't make any attempt to infer a DiViNa
		return f, false, nil
	}
	if len(finalManifest.ReadingOrder) == 0 {
		return f, false, nil
	}

	// First, we pick up on comic signals in the <metadata>
	// Unlike some Japanese reading systems, we can't assume
	// all FXL is automatically a comic.
	metadata := metadataAdapter{
		epubVersion: packageDocument.EPUBVersion,
		items:       packageDocument.metadata.global,
		links:       packageDocument.metadata.links,
	}
	hasComicMetadata := hasComicMetadata(metadata)
	isDefinitelyComic := hasComicMetadata

	// *All* spine items are images, or they have a fallback to an image resource, for example:
	// <manifest>
	//   <item id="page1" href="page1.jpg" media-type="image/jpeg" />
	//   <item id="page1-html" href="page1.xhtml" media-type="application/xhtml+xml" fallback="page1" />
	// </manifest>
	// <spine>
	//   <itemref idref="page1-html"/>
	// </spine>
	// A fallback is meant to be an equivalent of its document, so the publisher
	// is telling us the pages are the images.
	pages := make([]comicPage, len(finalManifest.ReadingOrder))
	unresolved := 0
	for i, link := range finalManifest.ReadingOrder {
		pages[i] = comicPage{link: link, image: bitmapOf(link)}
		if pages[i].image == nil {
			unresolved++
		}
	}
	if unresolved == 0 {
		isDefinitelyComic = true
	}

	if !isDefinitelyComic {
		if level == DivinaSniffingLevelLight {
			// Nothing left to do without sniffing the spine items, which we don't do at this level
			return f, false, nil
		}

		// Without any sign of a comic, only a fixed layout publication whose
		// pages are nothing but an image is taken for one.
		if l := finalManifest.Metadata.Layout; l != manifest.LayoutFixed && l != manifest.LayoutScrolled {
			return f, false, nil
		}
	}

	if unresolved > 0 {
		if level == DivinaSniffingLevelLight {
			// The images of the other pages can only be found in their
			// documents, which aren't parsed at this level.
			return f, false, nil
		}

		// Sniff spine items
		sniffer := newPageSniffer(f, finalManifest, !hasComicMetadata)
		for i := range pages {
			if pages[i].resolved() {
				continue
			}
			if err := sniffer.sniff(ctx, &pages[i]); err != nil {
				if ctx.Err() != nil {
					return f, false, ctx.Err()
				}
				// This page can't be converted, so the publication stays a regular EPUB.
				return f, false, nil
			}
		}
	}

	blankPages, ok := convertToDivina(finalManifest, pages)
	if !ok {
		return f, false, nil
	}
	if len(blankPages) > 0 {
		f = blankPageFetcher{Fetcher: f, pages: blankPages}
	}
	return f, true, nil
}

// hasComicMetadata reports whether the package document says the publication
// is a comic.
func hasComicMetadata(metadata metadataAdapter) bool {
	isComic := func(values []string) bool {
		return slices.ContainsFunc(values, func(v string) bool {
			return strings.EqualFold(strings.TrimSpace(v), "comic")
		})
	}

	// Amazon's <meta name="book-type" content="comic"/>
	// and the mysterious <meta name="publication-type" content="comic"/>
	if isComic(metadata.Values(VocabularyMeta+"book-type")) || isComic(metadata.Values(VocabularyMeta+"publication-type")) {
		return true
	}

	// <dc:type>comic</dc:type>
	if isComic(metadata.Values(VocabularyDCTerms + "type")) {
		return true
	}

	// Open Manga Format <meta property="omf:version">omf.1.0</meta>
	// A package which doesn't declare the omf prefix keeps the raw property.
	return metadata.FirstValue(VocabularyOMF+"version") != "" || metadata.FirstValue("omf:version") != ""
}

// bitmapOf returns the link itself if it is a bitmap, or its first alternate
// which is one, following the fallback chain. It returns nil when finding the
// image the link displays requires reading its document.
func bitmapOf(link manifest.Link) *manifest.Link {
	if link.MediaType != nil && link.MediaType.IsBitmap() {
		return &link
	}
	for _, alternate := range link.Alternates {
		if img := bitmapOf(alternate); img != nil {
			return img
		}
	}
	return nil
}

// convertToDivina rewrites the manifest with the images of the pages in the
// reading order. It returns the generated images of the blank pages, by the
// path of their HREF, and false if the manifest wasn't converted.
func convertToDivina(m *manifest.Manifest, pages []comicPage) (map[string]func() []byte, bool) {
	var blankPages map[string]func() []byte
	readingOrder := make(manifest.LinkList, 0, len(pages))
	var skipped manifest.LinkList
	images := make(map[string]manifest.Link, len(pages)) // Images of the documents, by the path of the documents
	for _, page := range pages {
		if page.skip {
			skipped = append(skipped, page.link)
			continue
		}

		var img manifest.Link
		switch {
		case page.image != nil:
			img = *page.image
		case page.blank.valid():
			href, path, ok := blankPageHref(page.link)
			if !ok || m.LinkWithHref(href) != nil {
				// The generated image would take the place of a resource
				return nil, false
			}
			img = manifest.Link{
				Href:      manifest.NewHREF(href),
				MediaType: &mediatype.PNG,
				Width:     uint(page.blank.width),
				Height:    uint(page.blank.height),
			}
			if blankPages == nil {
				blankPages = make(map[string]func() []byte)
			}
			blankPages[path] = blankPagePNG(page.blank.width, page.blank.height)
		default:
			return nil, false
		}

		if img.Href.String() == page.link.Href.String() {
			// The item of the reading order already is a bitmap
			readingOrder = append(readingOrder, img)
			continue
		}

		// The spread is given by the itemref of the document
		if spread := page.link.Properties.Page(); spread != manifest.PageNone {
			properties := make(manifest.Properties, len(img.Properties)+1)
			maps.Copy(properties, img.Properties) // Don't change the properties shared with the link in the resources
			properties["page"] = string(spread)
			img.Properties = properties
		}

		// The document is kept as an alternate of its image, without the
		// image it already had as one.
		doc := page.link
		doc.Alternates = slices.DeleteFunc(slices.Clone(doc.Alternates), func(l manifest.Link) bool {
			return l.Href.String() == img.Href.String()
		})
		if len(doc.Alternates) == 0 {
			doc.Alternates = nil
		}
		img.Alternates = append(slices.Clone(img.Alternates), doc)

		readingOrder = append(readingOrder, img)
		if path, ok := hrefPath(doc.Href); ok {
			images[path] = img
		}
	}
	if len(readingOrder) == 0 {
		return nil, false
	}

	// Images in the reading order aren't resources anymore, while the
	// documents which aren't pages are.
	inReadingOrder := make(map[string]struct{}, len(readingOrder))
	for _, link := range readingOrder {
		inReadingOrder[link.Href.String()] = struct{}{}
	}
	resources := make(manifest.LinkList, 0, len(m.Resources)+len(skipped))
	for _, link := range m.Resources {
		if _, ok := inReadingOrder[link.Href.String()]; !ok {
			resources = append(resources, link)
		}
	}
	resources = append(resources, skipped...)

	// Navigation now points to the images of the documents.
	m.TableOfContents = retargetLinks(m.TableOfContents, images)
	for role, collections := range m.Subcollections {
		m.Subcollections[role] = retargetCollections(collections, images)
	}

	m.ReadingOrder = readingOrder
	m.Resources = resources

	// The reading order no longer conforms to the EPUB profile, which
	// requires HTML documents.
	profiles := slices.DeleteFunc(slices.Clone(m.Metadata.ConformsTo), func(p manifest.Profile) bool {
		return p == manifest.ProfileEPUB
	})
	if !slices.Contains(profiles, manifest.ProfileDivina) {
		profiles = append(profiles, manifest.ProfileDivina)
	}
	m.Metadata.ConformsTo = profiles

	// A Divina can't be reflowable
	if m.Metadata.Layout != manifest.LayoutScrolled {
		m.Metadata.Layout = manifest.LayoutFixed
	}

	return blankPages, true
}

// hrefPath returns the normalized path of an HREF, without its query and fragment.
func hrefPath(h manifest.HREF) (string, bool) {
	u := h.Resolve(nil, nil)
	if u == nil || url.IsRemoteReference(u) {
		return "", false
	}
	return u.Normalize().Path(), true
}

// retargetLinks points the links to documents of pages to the images of the
// pages instead. The fragment of a link, which identifies a part of the
// document, is dropped.
func retargetLinks(links manifest.LinkList, images map[string]manifest.Link) manifest.LinkList {
	if len(links) == 0 {
		return links
	}
	ret := make(manifest.LinkList, len(links))
	for i, link := range links {
		if path, ok := hrefPath(link.Href); ok {
			if img, ok := images[path]; ok {
				link.Href = img.Href
				if link.MediaType != nil {
					link.MediaType = img.MediaType
				}
			}
		}
		link.Children = retargetLinks(link.Children, images)
		ret[i] = link
	}
	return ret
}

func retargetCollections(collections []manifest.PublicationCollection, images map[string]manifest.Link) []manifest.PublicationCollection {
	ret := make([]manifest.PublicationCollection, len(collections))
	for i, c := range collections {
		c.Links = retargetLinks(c.Links, images)
		if len(c.Subcollections) > 0 {
			subcollections := make(manifest.PublicationCollectionMap, len(c.Subcollections))
			for role, sub := range c.Subcollections {
				subcollections[role] = retargetCollections(sub, images)
			}
			c.Subcollections = subcollections
		}
		ret[i] = c
	}
	return ret
}

// maxBlankPageSide bounds the size of the images generated for blank pages,
// which a crafted viewport could make huge. Real pages are much smaller.
const maxBlankPageSide = 8192

// blankPageHref returns the HREF of the image generated for a blank page,
// next to its document: blank.xhtml displays blank.xhtml.png. It returns the
// path of the HREF as well.
func blankPageHref(doc manifest.Link) (url.URL, string, bool) {
	path, ok := hrefPath(doc.Href)
	if !ok || path == "" {
		return nil, "", false
	}
	path += ".png"
	u, err := url.URLFromPath(path)
	if err != nil {
		return nil, "", false
	}
	return u, path, true
}

// blankImage is a white image, which doesn't hold its pixels in memory.
type blankImage struct{ width, height int }

func (b blankImage) ColorModel() color.Model { return color.GrayModel }
func (b blankImage) Bounds() image.Rectangle { return image.Rect(0, 0, b.width, b.height) }
func (b blankImage) At(x, y int) color.Color { return color.Gray{Y: 0xff} }

// blankPagePNG returns a function encoding a white PNG of the given size,
// once, when it is first called.
func blankPagePNG(width, height int) func() []byte {
	return sync.OnceValue(func() []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, blankImage{width: width, height: height}); err != nil {
			return nil // The resource then fails to be read
		}
		return buf.Bytes()
	})
}

// blankPageFetcher serves the images generated for the blank pages of a
// comic, and the other resources from the fetcher it wraps.
type blankPageFetcher struct {
	fetcher.Fetcher
	pages map[string]func() []byte // By the path of their HREF
}

// Get implements Fetcher
func (f blankPageFetcher) Get(ctx context.Context, link manifest.Link) fetcher.Resource {
	if path, ok := hrefPath(link.Href); ok {
		if data, ok := f.pages[path]; ok {
			return fetcher.NewBytesResource(link, data)
		}
	}
	return f.Fetcher.Get(ctx, link)
}
