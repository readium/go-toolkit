package pub

import (
	"context"
	"encoding/json"

	"github.com/readium/go-toolkit/pkg/content"
	"github.com/readium/go-toolkit/pkg/content/element"
	"github.com/readium/go-toolkit/pkg/content/iterator"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
)

// TODO content iterator special service link

var ContentLink = manifest.Link{
	Href:      manifest.MustNewHREFFromString(ServiceHrefPrefix+"content.json", false),
	MediaType: &mediatype.ReadiumContentDocument,
}

// TODO uri template or something so we're not just dumping entire content
// progression, href, cssselector, text context

// PositionsService implements Service
// Provides a way to extract the raw [Content] of a [Publication].
type ContentService interface {
	Service
	Content(start *manifest.Locator) content.Content // Creates a [Content] starting from the given [start] location.
}

// Implements ContentService
type DefaultContentService struct {
	context                          Context
	resourceContentIteratorFactories []iterator.ResourceContentIteratorFactory
	public                           bool
}

func GetForContentService(ctx context.Context, service ContentService, link manifest.Link) (fetcher.Resource, bool) {
	u, serviceURL := link.URL(nil, nil), ContentLink.URL(nil, nil)
	if !mayBeEquivalent(u, serviceURL) || !u.Equivalent(serviceURL) {
		return nil, false
	}

	elements, err := content.ContentElements(ctx, service.Content(nil))
	if err != nil {
		return fetcher.NewFailureResource(ContentLink, fetcher.Other(err)), false
	}

	return fetcher.NewBytesResource(ContentLink, func() []byte {
		// Warning: this can be a massive payload since it's the entire content of the publication right now
		bin, _ := json.Marshal(elements)
		return bin
	}), true
}

func (s DefaultContentService) Close() {}

func (s DefaultContentService) Links() manifest.LinkList {
	if !s.public {
		return nil
	}
	return manifest.LinkList{ContentLink}
}

func (s DefaultContentService) Get(ctx context.Context, link manifest.Link) (fetcher.Resource, bool) {
	// Checked before s is made an interface, which copies it to the heap.
	if !s.public || !mayBeEquivalent(link.URL(nil, nil), ContentLink.URL(nil, nil)) {
		return nil, false
	}
	return GetForContentService(ctx, s, link)
}

func (s DefaultContentService) Content(start *manifest.Locator) content.Content {
	return contentImplementation{
		context:                          s.context,
		start:                            start,
		resourceContentIteratorFactories: s.resourceContentIteratorFactories,
	}
}

type contentImplementation struct {
	context                          Context
	start                            *manifest.Locator
	resourceContentIteratorFactories []iterator.ResourceContentIteratorFactory
}

func (c contentImplementation) Iterator() iterator.Iterator {
	return iterator.NewPublicationContent(
		c.context.Manifest,
		c.context.Fetcher,
		c.start,
		c.resourceContentIteratorFactories,
	)
}

func (c contentImplementation) Elements(ctx context.Context) ([]element.Element, error) {
	return content.ContentElements(ctx, c)
}

func (c contentImplementation) Text(ctx context.Context, separator *string) (string, error) {
	return content.ContentText(ctx, c, separator)
}

func DefaultContentServiceFactory(resourceContentIteratorFactories []iterator.ResourceContentIteratorFactory) ServiceFactory {
	return func(context Context, public bool) Service {
		return DefaultContentService{
			context:                          context,
			resourceContentIteratorFactories: resourceContentIteratorFactories,
			public:                           public,
		}
	}
}
