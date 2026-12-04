package fetcher

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path"
	"sync"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/internal/rootfs"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
)

// Provides access to entries of an archive.
type ArchiveFetcher struct {
	archive   archive.Archive
	closeOnce sync.Once
}

// fileHREF returns the href of the file at the given path, relative to the
// root of a fetcher. File names are paths, not encoded hrefs:
// "page%20one.txt" isn't "page one.txt", and "a#b.txt" isn't "a". A path
// which is a URL of that same path keeps the spelling it was always listed
// with, e.g. "[x].jpg" rather than "%5Bx%5D.jpg", so that hrefs saved by
// clients, such as locators, still match.
func fileHREF(p string) (manifest.HREF, error) {
	if u, err := url.URLFromString(p); err == nil {
		if r, ok := u.(url.RelativeURL); ok {
			if raw := r.Raw(); r.Path() == p && raw.Host == "" && raw.RawQuery == "" && raw.Fragment == "" && !raw.ForceQuery {
				return manifest.NewHREF(u), nil
			}
		}
	}
	u, err := url.URLFromPath(p)
	if err != nil {
		return manifest.HREF{}, err
	}
	return manifest.NewHREF(u), nil
}

// Exhaustive implements [Exhaustive]: the links are the entries of the
// archive.
func (f *ArchiveFetcher) Exhaustive() bool { return true }

// Links implements Fetcher
func (f *ArchiveFetcher) Links(ctx context.Context) (manifest.LinkList, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var links manifest.LinkList
	appendEntry := func(af archive.Entry) error {
		fp := path.Clean(af.Path())
		href, err := fileHREF(fp)
		if err != nil {
			return err
		}
		link := manifest.Link{
			Href: href,
		}
		ext := path.Ext(fp)
		if ext != "" {
			if mt := mediatype.OfExtension(ext[1:]); mt != nil {
				link.MediaType = mt
			}
		}
		links = append(links, link)
		return nil
	}

	if walker, ok := f.archive.(archive.EntriesWalker); ok {
		links = make(manifest.LinkList, 0)
		if err := walker.WalkEntries(ctx, appendEntry); err != nil {
			return nil, err
		}
		return links, nil
	}

	// Archives whose listing may fail report it: the links of an
	// incomplete listing aren't exhaustive.
	var entries []archive.Entry
	if lister, ok := f.archive.(archive.EntriesLister); ok {
		var err error
		if entries, err = lister.ListEntries(); err != nil {
			return nil, err
		}
	} else {
		entries = f.archive.Entries()
	}
	links = make(manifest.LinkList, 0, len(entries))
	for _, af := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := appendEntry(af); err != nil {
			return nil, err
		}
	}
	return links, nil
}

// Get implements Fetcher
func (f *ArchiveFetcher) Get(ctx context.Context, link manifest.Link) Resource {
	// use decoded path for archive entry lookup to support files with spaces and special characters
	entryPath, ok := localPath(link)
	if !ok {
		return NewFailureResource(link, NotFound(errNotLocal))
	}
	// Dot segments are resolved, as for any URL: "./c:file.txt" is the
	// spelling of "c:file.txt" as a relative URL. A path escaping the
	// archive keeps its "..", which archives refuse.
	entry, err := f.archive.Entry(path.Clean(entryPath))
	if err != nil {
		if errors.Is(err, rootfs.ErrNotRegular) {
			return NewFailureResource(link, NotFound(err))
		}
		return NewFailureResource(link, OsErrorToException(err))
	}

	// Compute archive properties
	cl := entry.CompressedLength()
	isCompressed := cl > 0
	if cl == 0 {
		cl = entry.Length()
	}

	er := &entryResource{
		link:         link,
		entry:        entry,
		entryLength:  cl,
		isCompressed: isCompressed,
	}

	return er
}

// Close implements Fetcher. The archive is closed once, however many times
// the fetcher is closed (e.g. through a wrapping fetcher).
func (f *ArchiveFetcher) Close() {
	f.closeOnce.Do(f.archive.Close)
}

func NewArchiveFetcher(a archive.Archive) *ArchiveFetcher {
	return &ArchiveFetcher{
		archive: a,
	}
}

func NewArchiveFetcherFromPath(ctx context.Context, path string) (*ArchiveFetcher, error) {
	return NewArchiveFetcherFromPathWithFactory(ctx, path, archive.NewArchiveFactory())
}

func NewArchiveFetcherFromPathWithFactory(ctx context.Context, path string, factory archive.ArchiveFactory) (*ArchiveFetcher, error) {
	pth, err := url.FromFilepath(path)
	if err != nil {
		return nil, err
	}

	a, err := factory.Open(ctx, pth, "")
	if err != nil {
		return nil, err
	}
	return &ArchiveFetcher{
		archive: a,
	}, nil
}

func NewArchiveFetcherFromURLWithFactory(ctx context.Context, url url.URL, factory archive.ArchiveFactory) (*ArchiveFetcher, error) {
	a, err := factory.Open(ctx, url, "")
	if err != nil {
		return nil, err
	}
	return &ArchiveFetcher{
		archive: a,
	}, nil
}

func NewArchiveFetcherFromURLWithFactoryAndContext(ctx context.Context, url url.URL, factory archive.SchemeSpecificArchiveFactory) (*ArchiveFetcher, error) {
	var a archive.Archive
	var err error
	if f, ok := factory.(archive.ArchiveFactory); ok {
		a, err = f.Open(ctx, url, "")
	} else {
		return nil, errors.New("factory does not implement ArchiveFactory")
	}
	if err != nil {
		return nil, err
	}
	return &ArchiveFetcher{
		archive: a,
	}, nil
}

// Resource from archive entry
type entryResource struct {
	link         manifest.Link
	entry        archive.Entry
	entryLength  uint64
	isCompressed bool

	// Most metadata reads only need the entry bytes or length. Allocate the
	// extension maps only when requested, keeping one mutable map per resource.
	propertiesOnce sync.Once
	properties     manifest.Properties
}

// File implements Resource
func (r *entryResource) File() string {
	return ""
}

// Stable implements Stable, for the entries of the archives reporting it.
func (r *entryResource) Stable() bool {
	se, ok := r.entry.(archive.StableEntry)
	return ok && se.Stable()
}

// PinFile implements FilePinner, for the entries of exploded archives.
func (r *entryResource) PinFile(info fs.FileInfo) error {
	pe, ok := r.entry.(archive.PinnableEntry)
	if !ok {
		return ErrNotFileBacked
	}
	r.entry = pe.Pin(info)
	return nil
}

// FileInfo implements FileBacked, for the entries of exploded archives.
func (r *entryResource) FileInfo() (fs.FileInfo, error) {
	if fe, ok := r.entry.(archive.FileEntry); ok {
		return fe.FileInfo()
	}
	return nil, ErrNotFileBacked
}

// Close implements Resource
func (r *entryResource) Close() {
	// Nothing needs to be done at the moment
}

// Link implements Resource
func (r *entryResource) Link() manifest.Link {
	return r.link
}

// Properties implements Resource
func (r *entryResource) Properties() manifest.Properties {
	r.propertiesOnce.Do(func() {
		r.properties = manifest.Properties{
			"https://readium.org/webpub-manifest/properties#archive": map[string]any{
				"entryLength":       r.entryLength,
				"isEntryCompressed": r.isCompressed,
			},
		}
	})
	return r.properties
}

// Read implements Resource
func (r *entryResource) Read(ctx context.Context, start int64, end int64) ([]byte, *ResourceError) {
	data, err := r.entry.Read(start, end)
	if err == nil {
		return data, nil
	}

	// Bad range
	if err.Error() == "range not satisfiable" {
		return nil, RangeNotSatisfiable(errors.New("end of range smaller than start"))
	}

	// Other error
	return nil, Other(err)
}

// Stream implements Resource
func (r *entryResource) Stream(ctx context.Context, w io.Writer, start int64, end int64) (int64, *ResourceError) {
	n, err := r.entry.Stream(w, start, end)
	if err == nil {
		return n, nil
	}

	// Bad range
	if err.Error() == "range not satisfiable" {
		return -1, RangeNotSatisfiable(errors.New("end of range smaller than start"))
	}

	// Other error
	return -1, Other(err)
}

// HasEfficientStream implements EfficientStreamer. Stored (uncompressed)
// entries are streamed by seeking straight to the requested range of the
// archive, so Stream reads only what is requested even from a remote archive.
// Deflate-compressed entries are excluded: a ranged Stream has to decompress
// from the start of the entry on every call, whereas Read uses a random-access
// index that persists across calls.
func (r *entryResource) HasEfficientStream() bool {
	return r.entry.CompressedAs(archive.CompressionMethodStore)
}

// CompressedAs implements CompressedResource
func (r *entryResource) CompressedAs(compressionMethod archive.CompressionMethod) bool {
	return r.entry.CompressedAs(compressionMethod)
}

// CompressedLength implements CompressedResource
func (r *entryResource) CompressedLength(ctx context.Context) int64 {
	return int64(r.entry.CompressedLength())
}

// CRC32Checksum implements CompressedResource
func (r *entryResource) CRC32Checksum(ctx context.Context) *uint32 {
	return r.entry.CRC32Checksum()
}

// StreamCompressed implements CompressedResource
func (r *entryResource) StreamCompressed(ctx context.Context, w io.Writer) (int64, *ResourceError) {
	i, err := r.entry.StreamCompressed(w)
	if err == nil {
		return i, nil
	}
	return -1, Other(err)
}

// StreamCompressedGzip implements CompressedResource
func (r *entryResource) StreamCompressedGzip(ctx context.Context, w io.Writer) (int64, *ResourceError) {
	i, err := r.entry.StreamCompressedGzip(w)
	if err == nil {
		return i, nil
	}
	return -1, Other(err)
}

// ReadCompressed implements CompressedResource
func (r *entryResource) ReadCompressed(ctx context.Context) ([]byte, *ResourceError) {
	i, err := r.entry.ReadCompressed()
	if err == nil {
		return i, nil
	}
	return nil, Other(err)
}

// ReadCompressedGzip implements CompressedResource
func (r *entryResource) ReadCompressedGzip(ctx context.Context) ([]byte, *ResourceError) {
	i, err := r.entry.ReadCompressedGzip()
	if err == nil {
		return i, nil
	}
	return nil, Other(err)
}

// Length implements Resource
func (r *entryResource) Length(ctx context.Context) (int64, *ResourceError) {
	return int64(r.entry.Length()), nil
}
