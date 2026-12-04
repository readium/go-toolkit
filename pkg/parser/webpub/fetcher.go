package webpub

import (
	"context"
	"errors"
	"net/http"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
)

// errAbsoluteHREF is the cause of the failure of a resource at an absolute
// HREF which can't be fetched. It doesn't name the URL: the resource's link
// does, and every read would otherwise copy it.
var errAbsoluteHREF = errors.New("cannot fetch absolute HREF")

// Serves the resources of a bare (exploded) Readium Web Publication Manifest:
// relative HREFs are resolved against the manifest's location by the [relative]
// fetcher, while absolute HTTP(S) HREFs are fetched with the [client], since a
// manifest is free to reference resources hosted anywhere.
type manifestResourceFetcher struct {
	relative fetcher.Fetcher
	client   *http.Client
	location url.URL
	allow    func(manifest url.URL, resource url.AbsoluteURL) bool
}

// Links implements fetcher.Fetcher
func (f *manifestResourceFetcher) Links(ctx context.Context) (manifest.LinkList, error) {
	return f.relative.Links(ctx)
}

// Get implements fetcher.Fetcher
func (f *manifestResourceFetcher) Get(ctx context.Context, link manifest.Link) fetcher.Resource {
	if !link.Href.IsTemplated() {
		if u, ok := link.URL(nil, nil).(url.AbsoluteURL); ok {
			if u.IsHTTP() && f.client != nil {
				if f.allow != nil && !f.allow(f.location, u) {
					return fetcher.NewFailureResource(link, fetcher.Forbidden(ErrRemoteResourceRefused))
				}
				return fetcher.NewHTTPResource(link, f.client, u)
			}
			return fetcher.NewFailureResource(link, fetcher.NotFound(errAbsoluteHREF))
		}
	}
	return f.relative.Get(ctx, link)
}

// Close implements fetcher.Fetcher
func (f *manifestResourceFetcher) Close() {
	f.relative.Close()
}
