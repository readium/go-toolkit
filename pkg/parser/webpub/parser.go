package webpub

import (
	"context"
	stderrors "errors"
	"net/http"
	"path"
	"strings"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/parser/epub"
	"github.com/readium/go-toolkit/pkg/parser/pdf"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/readium/go-toolkit/pkg/util/url"
)

// ErrRemoteResourceRefused is the cause of the failure of a resource at an
// absolute HTTP(S) HREF that the host refused: see [WithRemoteResources].
var ErrRemoteResourceRefused = stderrors.New("remote resource refused")

// Option configures a [WebPubParser].
type Option func(*WebPubParser)

// WithLocalParentDirectories lets the resources of a bare manifest on the
// local file system be looked up as far as levels directories above the
// manifest's own, through HREFs such as `../audio/track.mp3`.
//
// By default, they are looked up in the manifest's directory only: a manifest
// is free to climb, and the publication would otherwise be rooted wherever its
// HREFs reach, making any file of the disk, declared or not, one of its
// resources. HREFs climbing further than allowed are kept as they are, and
// their resources are not found. A manifest whose location is a relative URL
// is taken for one on the local file system. Manifests on HTTP(S), S3 or GCS
// are rooted at the topmost directory their HREFs reach, as before.
func WithLocalParentDirectories(levels int) Option {
	return func(p *WebPubParser) {
		p.localParentLevels = max(levels, 0)
	}
}

// WithRemoteResources decides which absolute HTTP(S) HREFs of a bare manifest
// are fetched with the parser's HTTP client: allow is called with the
// manifest's location and the resource's URL each time the publication's
// fetcher is asked for such a resource, before any request for it, and a
// resource it refuses fails as forbidden, with [ErrRemoteResourceRefused] for
// its cause, without any request. A host can for instance refuse every remote
// resource of a manifest on the local file system. By default, every absolute
// HTTP(S) HREF is fetched.
func WithRemoteResources(allow func(manifest url.URL, resource url.AbsoluteURL) bool) Option {
	return func(p *WebPubParser) {
		p.allowRemote = allow
	}
}

// Parses any Readium Web Publication package or manifest, e.g. WebPub, Audiobook, DiViNa, LCPDF...
type WebPubParser struct {
	client            *http.Client
	localParentLevels int
	allowRemote       func(manifest url.URL, resource url.AbsoluteURL) bool
}

func NewParser(client *http.Client) WebPubParser {
	return NewParserWithOptions(client)
}

// NewParserWithOptions returns a parser like [NewParser], configured with opts.
func NewParserWithOptions(client *http.Client, opts ...Option) WebPubParser {
	p := WebPubParser{
		client: client,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&p)
		}
	}
	return p
}

func isLocal(u url.URL) bool {
	if u == nil {
		return false
	}
	if abs, ok := u.(url.AbsoluteURL); ok {
		return abs.IsFile()
	}
	return true
}

// Parse implements PublicationParser
func (p WebPubParser) Parse(ctx context.Context, a asset.PublicationAsset, f fetcher.Fetcher) (*pub.Builder, error) {
	mediaType := a.MediaType(ctx)
	if !isMediatypeReadiumWebPubProfile(mediaType) {
		return nil, nil
	}

	isPackage := !mediaType.IsRwpm()

	lFetcher := f
	var manifestJSON map[string]any
	if isPackage {
		res := lFetcher.Get(ctx, manifest.Link{Href: manifest.MustNewHREFFromString("manifest.json", false)})
		mjr, rerr := fetcher.ReadResourceAsJSONUpTo(ctx, res, manifest.MaxManifestSize)
		res.Close()
		if rerr != nil {
			return nil, errors.Wrap(rerr, "failed reading manifest.json from package")
		}
		manifestJSON = mjr
	} else {
		// For a single manifest file, reads the first (and only) file in the fetcher.
		links, err := lFetcher.Links(ctx)
		if err != nil {
			return nil, err
		}
		if len(links) == 0 {
			return nil, errors.New("links is empty")
		}
		res := lFetcher.Get(ctx, links[0])
		mj, rerr := fetcher.ReadResourceAsJSONUpTo(ctx, res, manifest.MaxManifestSize)
		res.Close()
		if rerr != nil {
			return nil, errors.Wrap(rerr, "failed reading manifest")
		}
		manifestJSON = mj
	}

	m, err := manifest.ManifestFromJSON(manifestJSON, isPackage)
	if err != nil {
		return nil, errors.Wrap(err, "failed parsing RWPM Manifest")
	}

	if err := checkProfileRequirements(mediaType, m); err != nil {
		return nil, err
	}

	if !isPackage {
		// For a bare manifest, we discard the [fetcher] provided by the Streamer, because it was
		// only used to read the manifest file. Resources are fetched relative to the manifest's
		// own location instead, whether it's on a local file system or on a remote server.
		relativeAsset, ok := a.(asset.RelativePublicationAsset)
		if !ok {
			return nil, errors.New("asset does not provide access to resources relative to the manifest")
		}

		// The publication is rooted at the topmost directory reached by the manifest's
		// HREFs, e.g. one level above the manifest for `../audio/track.mp3`.
		maxUp := 0
		m.TransformHREFs(func(h manifest.HREF) manifest.HREF {
			if up := parentEscapeDepth(h); up > maxUp {
				maxUp = up
			}
			return h
		})

		location := relativeAsset.Location()
		// On the local file system, no higher than the host allows.
		contained := isLocal(location) && maxUp > p.localParentLevels
		if contained {
			maxUp = p.localParentLevels
		}
		rootRef := "./"
		if maxUp > 0 {
			rootRef = strings.Repeat("../", maxUp)
		}
		root := location.Resolve(url.MustURLFromString(rootRef))

		// HREFs reaching outside the manifest's directory are normalized to the publication
		// root, like the resources of a package: `../audio/track.mp3` referenced from
		// `manifest/manifest.json` becomes `audio/track.mp3`, and a `cover.jpg` next to the
		// manifest becomes `manifest/cover.jpg`. This keeps the manifest and the fetcher
		// consistent when the publication is served under a single base URL.
		if maxUp > 0 {
			dir := location.Resolve(url.MustURLFromString("./"))
			m.TransformHREFs(func(h manifest.HREF) manifest.HREF {
				if h.IsTemplated() {
					return h
				}
				u := h.Resolve(nil, nil)
				if u == nil {
					return h
				}
				// Fragment-only and query-only HREFs (e.g. a `#part1` TOC entry) point
				// within the manifest itself and must not become path links.
				if u.Path() == "" {
					return h
				}
				// An HREF climbing above the root the host allows is left as it is, and
				// isn't found: made relative to the root, its excess `..` would be dropped.
				if contained && parentEscapeDepth(h) > maxUp {
					return h
				}
				rel := root.Relativize(dir.Resolve(u))
				if _, ok := rel.(url.AbsoluteURL); ok {
					// The HREF points outside the publication root: an absolute URL
					// (e.g. a resource hosted elsewhere) or a root-absolute path.
					// Leave it untouched rather than storing a mangled absolute form;
					// absolute HTTP(S) HREFs are fetched as-is and other HREFs resolve
					// against the publication root by the relative fetcher.
					return h
				}
				return manifest.NewHREF(rel)
			})
		}

		relativeFetcher, err := relativeAsset.CreateRelativeFetcher(ctx, root)
		if err != nil {
			return nil, errors.Wrap(err, "failed creating a fetcher for the manifest's resources")
		}
		lFetcher = &manifestResourceFetcher{
			relative: relativeFetcher,
			client:   p.client,
			location: location,
			allow:    p.allowRemote,
		}
	}

	serviceFactories := make(map[pub.ServiceName]pub.ServiceFactory)

	switch {
	case len(m.ReadingOrder) == 1 && m.ReadingOrder.AllMatchMediaType(&mediatype.PDF):
		// The positions service only supports a single PDF in the reading order. It
		// is chosen by the reading order rather than by the profiles the manifest
		// claims: it counts the pages of a PDF document.
		serviceFactories[pub.PositionsService_Name] = pdf.PositionsServiceFactory()
	case m.ConformsTo(manifest.ProfileDivina):
		serviceFactories[pub.PositionsService_Name] = pub.PerResourcePositionsServiceFactory(mediatype.MustNewOfString("image/*"))
	case m.ConformsTo(manifest.ProfileEPUB):
		serviceFactories[pub.PositionsService_Name] = epub.PositionsServiceFactory(nil)
	}

	// Guided navigation for (X)HTML contents in the reading order or the resources,
	// and media overlays for items with SMIL alternates. Both factories create no
	// service when the publication has nothing for them.
	serviceFactories[pub.GuidedNavigationService_Name] = pub.HTMLGuidedNavigationServiceFactory()
	serviceFactories[pub.MediaOverlayService_Name] = epub.MediaOverlayFactory()

	var servicesBuilder *pub.ServicesBuilder
	if len(serviceFactories) > 0 {
		servicesBuilder = pub.NewServicesBuilder(serviceFactories)
	}
	return pub.NewBuilder(*m, lFetcher, servicesBuilder), nil
}

// Checks that the manifest conforms to the profiles implied by the asset's media type.
// The requirements are based on the media type rather than `metadata.conformsTo`, which a bare
// manifest is not required to declare: [manifest.Manifest.ConformsTo] also infers conformance
// from the reading order.
func checkProfileRequirements(mt mediatype.MediaType, m *manifest.Manifest) error {
	// Checks the requirements from the LCPDF specification.
	// https://readium.org/lcp-specs/notes/lcp-for-pdf.html
	if mt.Equal(&mediatype.LCPProtectedPDF) && (len(m.ReadingOrder) == 0 || !m.ReadingOrder.AllMatchMediaType(&mediatype.PDF)) {
		return errors.New("publication does not conform to the LCPDF specification")
	}

	if mt.Matches(&mediatype.ReadiumAudiobook, &mediatype.ReadiumAudiobookManifest, &mediatype.LCPProtectedAudiobook) &&
		!m.ConformsTo(manifest.ProfileAudiobook) {
		return errors.New("publication does not conform to the Audiobook profile")
	}

	if mt.Matches(&mediatype.ReadiumDivina, &mediatype.ReadiumDivinaManifest) &&
		!m.ConformsTo(manifest.ProfileDivina) {
		return errors.New("publication does not conform to the Divina profile")
	}

	return nil
}

// Returns how many levels above the manifest's directory the HREF reaches,
// e.g. 1 for `../audio/track.mp3` and 0 for `audio/track.mp3`.
func parentEscapeDepth(h manifest.HREF) int {
	if h.IsTemplated() {
		return 0
	}
	u := h.Resolve(nil, nil)
	if u == nil {
		return 0
	}
	if _, ok := u.(url.AbsoluteURL); ok {
		return 0
	}

	p := path.Clean(u.Path())
	depth := 0
	for p == ".." || strings.HasPrefix(p, "../") {
		depth++
		p = strings.TrimPrefix(strings.TrimPrefix(p, ".."), "/")
	}
	return depth
}

func isMediatypeReadiumWebPubProfile(mt mediatype.MediaType) bool {
	return mt.Matches(
		&mediatype.ReadiumWebpub, &mediatype.ReadiumWebpubManifest,
		&mediatype.ReadiumAudiobook, &mediatype.ReadiumAudiobookManifest, &mediatype.LCPProtectedAudiobook,
		&mediatype.ReadiumDivina, &mediatype.ReadiumDivinaManifest, &mediatype.LCPProtectedPDF,
	)
}
