package streamer

import (
	"context"
	"net/http"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/parser"
	"github.com/readium/go-toolkit/pkg/parser/audio"
	"github.com/readium/go-toolkit/pkg/parser/epub"
	"github.com/readium/go-toolkit/pkg/parser/image"
	"github.com/readium/go-toolkit/pkg/parser/pdf"
	"github.com/readium/go-toolkit/pkg/parser/webpub"
	"github.com/readium/go-toolkit/pkg/protection"
	"github.com/readium/go-toolkit/pkg/pub"
)

// Streamer opens a `Publication` using a list of parsers.
//
// The `Streamer` is configured to use Readium's default parsers, which you can
// bypass using `Config.IgnoreDefaultParsers`. However, you can provide
// additional `Config.Parsers` which will take precedence over the default
// ones. This can also be used to provide an alternative configuration of a
// default parser.
type Streamer struct {
	parsers            []parser.PublicationParser
	inferA11yMetadata  InferA11yMetadata
	inferPageCount     bool
	inferIgnoredImages manifest.HashList
	archiveFactory     archive.ArchiveFactory
	// TODO pdfFactory
	httpClient          *http.Client
	onCreatePublication OnCreatePublicationFunc
	addServicelinks     bool
	contentProtections  []protection.ContentProtection
}

type OnCreatePublicationFunc func(builder *pub.Builder) error

type Config struct {
	Parsers              []parser.PublicationParser     // Parsers used to open a publication, in addition to the default parsers.
	IgnoreDefaultParsers bool                           // When true, only parsers provided in parsers will be used.
	InferA11yMetadata    InferA11yMetadata              // When not empty, additional accessibility metadata will be infered from the manifest.
	InferPageCount       bool                           // When true, will infer `metadata.numberOfPages` from the generated position list.
	InferIgnoredImages   manifest.HashList              // An optional list of hashes of images, to use in finding images that can be ignored when inferring accessibility metadata.
	ArchiveFactory       archive.ArchiveFactory         // Opens an archive (e.g. ZIP, RAR), optionally protected by credentials.
	HttpClient           *http.Client                   // Service performing HTTP requests.
	OnCreatePublication  OnCreatePublicationFunc        // Called on every parsed [pub.Builder]. It can be used to modify the manifest, the root container or the list of service factories of a [pub.Publication]
	AddServiceLinks      bool                           // When true, services will add their links to the publication manifest. This can also be adjusted for individual services in `OnCreatePublication`
	ContentProtections   []protection.ContentProtection // Unlock protected publications, e.g. with LCP, using the credentials given to [Streamer.Open]. The first one recognizing a publication's protection unlocks it.
	WebPubOptions        []webpub.Option                // Configure the default parser of Readium Web Publications, e.g. with [webpub.WithLocalParentDirectories].
}

type InferA11yMetadata uint8

const (
	// No accessibility metadata will be infered.
	InferA11yMetadataNo InferA11yMetadata = 0 + iota
	// Accessibility metadata will be infered from the manifest and merged in
	// the `Accessibility` object.
	InferA11yMetadataMerged
	// Accessibility metadata will be infered from the manifest and added
	// separately in the `InferredAccessibility` object.
	InferA11yMetadataSplit
)

func New(config Config) Streamer {
	if config.HttpClient == nil {
		config.HttpClient = http.DefaultClient // TODO: better default HTTP client
	}
	if config.ArchiveFactory == nil {
		config.ArchiveFactory = archive.NewArchiveFactory()
	}

	defaultParsers := []parser.PublicationParser{
		epub.NewParser(nil), // TODO pass strategy
		pdf.NewParser(),
		webpub.NewParserWithOptions(config.HttpClient, config.WebPubOptions...),
		image.NewParser(),
		audio.NewRichParser(),
	}

	if !config.IgnoreDefaultParsers {
		config.Parsers = append(config.Parsers, defaultParsers...)
	}

	return Streamer{
		parsers:             config.Parsers,
		inferA11yMetadata:   config.InferA11yMetadata,
		inferPageCount:      config.InferPageCount,
		inferIgnoredImages:  config.InferIgnoredImages,
		archiveFactory:      config.ArchiveFactory,
		httpClient:          config.HttpClient,
		onCreatePublication: config.OnCreatePublication,
		addServicelinks:     config.AddServiceLinks,
		contentProtections:  config.ContentProtections,
	}
}

func sameFetcher(a, b any) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}

// Parses a [Publication] from the given asset.
func (s Streamer) Open(ctx context.Context, a asset.PublicationAsset, credentials string) (*pub.Publication, error) {
	fetcher, err := a.CreateFetcher(ctx, asset.Dependencies{
		ArchiveFactory: s.archiveFactory,
	}, credentials)
	if err != nil {
		return nil, err
	}
	// Unless the publication is returned, whose Close closes it, what Open
	// made is closed on the way out, also when a protection, a parser, a hook
	// or a service panics: what the caller would have closed, had it been
	// returned, which is the publication, with its services, once built, or
	// the builder's fetcher, once a parser made one; and the fetcher, or the
	// one a protection replaced it with, which closes the original, unless it
	// is the publication's. A fetcher wrapping it, as an EPUB's, closes it as
	// well: the toolkit's fetchers ignore a second Close.
	opened := false
	var builder *pub.Builder
	var publication *pub.Publication
	defer func() {
		if opened {
			return
		}
		var built any
		switch {
		case publication != nil && publication.Fetcher != nil:
			built = publication.Fetcher
			publication.Close()
		case builder != nil && builder.Fetcher != nil:
			built = builder.Fetcher
			builder.Fetcher.Close()
		}
		if !sameFetcher(built, fetcher) {
			fetcher.Close()
		}
	}()

	var protected *protection.ProtectedAsset
	for _, cp := range s.contentProtections {
		pa, err := cp.Open(ctx, a, fetcher, credentials)
		if err != nil {
			return nil, errors.Wrap(err, "failed unlocking protected asset")
		}
		if pa != nil {
			protected = pa
			if pa.Fetcher != nil {
				fetcher = pa.Fetcher
			}
			break
		}
	}

	for _, p := range s.parsers {
		pb, err := p.Parse(ctx, a, fetcher)
		if err != nil {
			return nil, errors.Wrap(err, "failed parsing asset")
		}
		if pb != nil {
			builder = pb
			break
		}
	}
	if builder == nil {
		return nil, parser.ErrNoParser
	}

	if s.addServicelinks {
		for _, name := range builder.ServicesBuilder.Services() {
			builder.ServicesBuilder.ExposeLinks(name)
		}
	}

	if protected != nil && protected.OnCreatePublication != nil {
		if err := protected.OnCreatePublication(builder); err != nil {
			return nil, errors.Wrap(err, "failed unlocking publication")
		}
	}

	if s.onCreatePublication != nil {
		if err := s.onCreatePublication(builder); err != nil {
			return nil, errors.Wrap(err, "failed creating publication")
		}
	}

	publication = builder.Build()

	err = s.inferA11yMetadataInPublication(ctx, publication)
	if err != nil {
		return nil, errors.Wrap(err, "failed inferring accessibility metadata in publication")
	}

	if s.inferPageCount && publication.Manifest.Metadata.NumberOfPages == nil {
		pageCount := uint(len(publication.Positions(ctx)))
		if pageCount > 0 {
			publication.Manifest.Metadata.NumberOfPages = &pageCount
		}
	}

	opened = true
	return publication, nil
}

func (s *Streamer) inferA11yMetadataInPublication(ctx context.Context, pub *pub.Publication) error {
	if s.inferA11yMetadata == InferA11yMetadataNo {
		return nil
	}
	inferredA11y, err := inferA11yMetadataInPublicationManifest(ctx, pub, s.inferIgnoredImages)
	if err != nil {
		return errors.Wrap(err, "failed inferring accessibility metadata in publication manifest")
	}
	if inferredA11y == nil {
		return nil
	}

	switch s.inferA11yMetadata {
	case InferA11yMetadataMerged:
		if pub.Manifest.Metadata.Accessibility == nil {
			pub.Manifest.Metadata.Accessibility = inferredA11y
		} else {
			pub.Manifest.Metadata.Accessibility.Merge(inferredA11y)
		}

	case InferA11yMetadataSplit:
		pub.Manifest.Metadata.SetOtherMetadata(manifest.InferredAccessibilityMetadataKey, inferredA11y)

	case InferA11yMetadataNo:
		return nil
	}
	return nil
}
