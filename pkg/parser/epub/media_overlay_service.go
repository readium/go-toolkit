package epub

import (
	"context"
	"slices"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/guidednavigation"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
)

// MediaOverlayFactory creates a service converting the SMIL media overlays of an
// EPUB/WebPub publication into guided navigation documents. Each SMIL alternate in
// the manifest is replaced with an expansion of [pub.MediaOverlayLink] referencing
// its resource — those swapped alternates are the only way the service surfaces in
// the manifest, it is never advertised in the manifest's links. It does not fall
// back to converting (X)HTML content (see [pub.HTMLGuidedNavigationServiceFactory]
// for that). When the publication has no SMIL alternates, no service is created.
func MediaOverlayFactory() pub.ServiceFactory {
	return func(context pub.Context, public bool) pub.Service {
		smilMap := make(map[string]manifest.Link)

		// Find and replace SMIL alternates with media overlay links
		process := func(link *manifest.Link) (href string, hasOverlay bool) {
			var moLink manifest.Link
			for j := range link.Alternates {
				alt := link.Alternates[j]
				if alt.MediaType == nil || !alt.MediaType.Equal(&mediatype.SMIL) {
					continue
				}
				if !hasOverlay {
					// Create the media overlay link of the item, once: it is the same
					// for each of its SMIL alternates, and expanding the item's href
					// for each would copy it as many times as a manifest lists them.
					href = link.Href.String()
					moLink = pub.MediaOverlayLink
					moLink.Href = manifest.NewHREF(moLink.URL(nil,
						map[string]string{
							"ref": href,
						},
					))
					hasOverlay = true
				}

				// Store the original SMIL alt in an internal map
				smilMap[href] = alt

				// Swap the original SMIL alt with the new media overlay link
				link.Alternates[j] = moLink
			}
			return href, hasOverlay
		}

		// Only reading order items are chained through next/prev links
		var guideIndexes []string
		for i := range context.Manifest.ReadingOrder {
			if href, ok := process(&context.Manifest.ReadingOrder[i]); ok {
				guideIndexes = append(guideIndexes, href)
			}
		}
		for i := range context.Manifest.Resources {
			process(&context.Manifest.Resources[i])
		}
		if len(smilMap) == 0 {
			// No media overlays anyway, don't set up service
			return nil
		}

		return &MediaOverlayService{
			fetcher:        context.Fetcher,
			smilAlternates: smilMap,
			guideIndexes:   guideIndexes,
		}
	}
}

// MediaOverlayService converts the SMIL media overlays of a publication's reading
// order and resources into guided navigation documents.
type MediaOverlayService struct {
	fetcher        fetcher.Fetcher
	smilAlternates map[string]manifest.Link
	guideIndexes   []string
	// TODO: smil parsing cache
}

func (s *MediaOverlayService) Close() {
	clear(s.smilAlternates)
	clear(s.guideIndexes)
}

func (s *MediaOverlayService) Links() manifest.LinkList {
	// The service is only surfaced through the swapped alternate links
	return nil
}

func (s *MediaOverlayService) HasGuideForResource(href string) bool {
	_, ok := s.smilAlternates[href]
	return ok
}

func (s *MediaOverlayService) GuideForResource(ctx context.Context, href string) (*guidednavigation.GuidedNavigationDocument, error) {
	link, ok := s.smilAlternates[href]
	if !ok {
		return nil, errors.New("resource has no media overlay")
	}
	res := s.fetcher.Get(ctx, link)
	defer res.Close()

	n, rerr := fetcher.ReadResourceAsXMLUpTo(ctx, res, MaxDocumentSize)
	if rerr != nil {
		return nil, rerr.Cause
	}

	// Convert SMIL to guided navigation document
	doc, err := ParseSMILDocument(n, link.URL(nil, nil))
	if err != nil {
		return nil, err
	}

	// Find the next and previous media overlays in the readingOrder
	// Then enhance the document with additional next/prev links.
	// Resources outside the reading order aren't part of the chain
	if idx := slices.Index(s.guideIndexes, href); idx >= 0 {
		if idx > 0 {
			l := pub.MediaOverlayLink
			l.Href = manifest.NewHREF(l.Href.Resolve(nil, map[string]string{
				"ref": s.guideIndexes[idx-1],
			}))
			l.Rels = append(l.Rels, "prev")
			doc.Links = append(doc.Links, l)
		}
		if idx < len(s.guideIndexes)-1 {
			l := pub.MediaOverlayLink
			l.Href = manifest.NewHREF(l.Href.Resolve(nil, map[string]string{
				"ref": s.guideIndexes[idx+1],
			}))
			l.Rels = append(l.Rels, "next")
			doc.Links = append(doc.Links, l)
		}
	}
	return doc, nil
}

func (s *MediaOverlayService) Get(ctx context.Context, link manifest.Link) (fetcher.Resource, bool) {
	// Not gated on the service being public: the swapped alternate links are in
	// the manifest unconditionally, so they must always be servable
	return pub.GetForMediaOverlayService(ctx, s, link)
}
