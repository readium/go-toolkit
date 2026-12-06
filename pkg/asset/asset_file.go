package asset

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
)

var zipSignatures = []string{
	"PK\x03\x04",
	"PK\x05\x06",
	"PK\x07\x08",
}

var rarSignatures = []string{
	"Rar!\x1a\x07\x01\x00",
	"Rar!\x1a\x07\x00",
}

// Represents a publication stored as a file on the local file system.
type FileAsset struct {
	uri                url.URL
	mediatype          *mediatype.MediaType
	knownMediaType     *mediatype.MediaType
	mediaTypeHint      string
	archiveFactory     archive.ArchiveFactory
	factoryGiven       bool
	sniffedWithFactory bool
}

func File(uri url.URL) *FileAsset {
	return &FileAsset{
		uri: uri,
	}
}

// Creates a [FileAsset] from a [File] and an optional media type, when known.
func FileWithMediaType(uri url.URL, mediatype *mediatype.MediaType) *FileAsset {
	return &FileAsset{
		uri:            uri,
		knownMediaType: mediatype,
	}
}

// Creates a [FileAsset] from a [File] and an optional media type hint.
// Providing a media type hint will improve performances when sniffing the media type.
func FileWithMediaTypeHint(uri url.URL, mediatypeHint string) *FileAsset {
	return &FileAsset{
		uri:           uri,
		mediaTypeHint: mediatypeHint,
	}
}

// Name implements PublicationAsset
func (a *FileAsset) Name() string {
	return a.uri.Filename()
}

func (a *FileAsset) realPath() string {
	// ToFilepath handles Windows drive paths in file URLs, e.g. file:///C:/dir.
	if u, ok := a.uri.(url.AbsoluteURL); ok && u.IsFile() {
		return filepath.ToSlash(u.ToFilepath())
	}
	return filepath.ToSlash(a.uri.Path())
}

// MediaType implements PublicationAsset
func (a *FileAsset) MediaType(ctx context.Context) mediatype.MediaType {
	if a.mediatype == nil {
		if a.knownMediaType != nil {
			a.mediatype = a.knownMediaType
		} else {
			fil, err := os.Open(a.realPath())
			if err == nil { // No problem opening the file
				defer fil.Close()
				a.mediatype = mediatype.OfFileWithArchiveFactory(ctx, fil, a.archiveFactory, []string{a.mediaTypeHint}, nil, mediatype.Sniffers)
				a.sniffedWithFactory = a.factoryGiven
			}
			if a.mediatype == nil { // Still nothing found
				a.mediatype = &mediatype.Binary
			}
		}
	}
	return *a.mediatype
}

func (a *FileAsset) useArchiveFactory(factory archive.ArchiveFactory) {
	if !a.factoryGiven {
		a.archiveFactory = factory
		a.factoryGiven = true
		if a.knownMediaType == nil && !a.sniffedWithFactory {
			a.mediatype = nil
		}
	}
}

func (a *FileAsset) meantAsArchive(path string) bool {
	if a.knownMediaType != nil {
		return a.knownMediaType.IsArchive()
	}
	if a.mediatype != nil && a.mediatype.IsArchive() {
		return true
	}
	var exts []string
	if ext := filepath.Ext(path); ext != "" {
		exts = []string{ext[1:]}
	}
	if mt := mediatype.Of([]string{a.mediaTypeHint}, exts, mediatype.Sniffers); mt != nil && mt.IsArchive() {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var start [8]byte
	n, err := io.ReadFull(f, start[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return false
	}
	if n >= 4 && slices.Contains(zipSignatures, string(start[:4])) {
		return true
	}
	for _, sig := range rarSignatures {
		if n >= len(sig) && string(start[:len(sig)]) == sig {
			return true
		}
	}
	return false
}

// Location implements RelativePublicationAsset
func (a *FileAsset) Location() url.URL {
	return a.uri
}

// CreateRelativeFetcher implements RelativePublicationAsset
func (a *FileAsset) CreateRelativeFetcher(ctx context.Context, root url.URL) (fetcher.Fetcher, error) {
	var rootPath string
	if u, ok := root.(url.AbsoluteURL); ok {
		if !u.IsFile() {
			return nil, errors.New("root of a file asset must be a file URL")
		}
		rootPath = u.ToFilepath()
	} else {
		rootPath = filepath.FromSlash(root.Path())
	}

	rootPath, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	// The fetcher is sandboxed to the publication root: the parser normalizes the
	// manifest's HREFs so that none escapes it, and HREFs handed to the publication
	// later (e.g. from an incoming server request) must not reach outside it either.
	return fetcher.NewFileFetcherWithOptions("", rootPath, fetcher.FileFetcherOptions{
		ArchiveFactory: a.archiveFactory,
	}), nil
}

// CreateFetcher implements PublicationAsset
func (a *FileAsset) CreateFetcher(ctx context.Context, dependencies Dependencies, credentials string) (fetcher.Fetcher, error) {
	if u, ok := a.uri.(url.AbsoluteURL); ok && !u.IsFile() {
		return nil, errors.New("file asset with absolute URL must have file:/// scheme")
	}

	rfp := a.realPath()
	stat, err := os.Stat(rfp)
	if err != nil {
		return nil, err
	}
	a.useArchiveFactory(dependencies.ArchiveFactory)
	options := fetcher.FileFetcherOptions{ArchiveFactory: dependencies.ArchiveFactory}
	if stat.IsDir() {
		return fetcher.NewFileFetcherWithOptions("", rfp, options), nil
	} else {
		factory, ok := dependencies.ArchiveFactory.(archive.SchemeSpecificArchiveFactory)
		if ok {
			// If we can narrow down the schemes the factory supports, we enforce it
			if !factory.CanOpen(url.SchemeFile) {
				return nil, errors.New("provided ArchiveFactory does not support file scheme")
			}
		}

		af, err := fetcher.NewArchiveFetcherFromPathWithFactory(ctx, rfp, dependencies.ArchiveFactory)
		if err == nil {
			return af, nil
		}
		if a.meantAsArchive(rfp) {
			return nil, err
		}

		return fetcher.NewFileFetcherWithOptions(a.Name(), rfp, options), nil
	}
}
