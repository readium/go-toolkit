package asset

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
)

const httpSniffLength = 64 << 10 // 64 KiB

var genericHTTPContentTypes = map[string]struct{}{
	"application/octet-stream":     {},
	"binary/octet-stream":          {},
	"application/x-zip-compressed": {},
	"application/x-zip":            {},
	"application/x-rar-compressed": {},
	"application/x-rar":            {},
	"application/force-download":   {},
	"application/download":         {},
	"application/x-download":       {},
	"application/unknown":          {},
}

// Represents a publication stored at an HTTP(S) URL.
type HTTPAsset struct {
	url    url.AbsoluteURL
	client *http.Client

	mediatype      *mediatype.MediaType
	knownMediaType *mediatype.MediaType

	asked         bool
	contentLength int64
	contentType   string
	start         []byte
	hasStart      bool
	startComplete bool
	manifest      []byte
}

func HTTP(client *http.Client, url url.AbsoluteURL) *HTTPAsset {
	return &HTTPAsset{
		client: client,
		url:    url,
	}
}

// Creates a [HTTPAsset] from a [File] and an optional media type, when known.
func HTTPWithMediaType(client *http.Client, url url.AbsoluteURL, mediatype *mediatype.MediaType) *HTTPAsset {
	return &HTTPAsset{
		client:         client,
		url:            url,
		knownMediaType: mediatype,
	}
}

// Name implements PublicationAsset
func (a *HTTPAsset) Name() string {
	return path.Base(a.url.Path())
}

func (a *HTTPAsset) probe(ctx context.Context) error {
	if a.asked {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, a.url.String(), nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	method := http.MethodHead

	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		_ = resp.Body.Close()
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, a.url.String(), nil)
		if err != nil {
			return err
		}
		resp, err = a.client.Do(req)
		if err != nil {
			return err
		}
		method = http.MethodGet
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return errors.Errorf("HTTP %s request failed with status code: %d", method, resp.StatusCode)
	}

	a.asked = true
	a.contentLength = resp.ContentLength
	contentType := resp.Header.Get("Content-Type")
	if contentType != "application/octet-stream" {
		a.contentType = contentType
	}
	if method == http.MethodGet && (a.knownMediaType == nil || a.knownMediaType.IsRwpm()) {
		a.readStart(resp)
	}
	return nil
}

func (a *HTTPAsset) readStart(resp *http.Response) {
	head := make([]byte, httpSniffLength)
	n, err := io.ReadFull(resp.Body, head)
	start := head[:n]
	a.start = start
	a.hasStart = true
	a.startComplete = err == io.EOF || err == io.ErrUnexpectedEOF
	if resp.ContentLength >= 0 && a.contentLength < 0 {
		a.contentLength = resp.ContentLength
	}

	trimmed := bytes.TrimSpace(bytes.TrimPrefix(start, []byte("\xef\xbb\xbf")))
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			a.manifest = start
			return
		}
		full := &extensions.LimitedBuffer{Limit: manifest.MaxManifestSize}
		_, _ = full.Write(start)
		if _, cerr := io.Copy(full, resp.Body); cerr == nil && !full.Exceeded {
			a.manifest = full.Bytes()
		}
	}
}

func tellsNothing(mt *mediatype.MediaType) bool {
	if mt == nil {
		return true
	}
	if mt.Matches(&mediatype.Binary, &mediatype.ZIP, &mediatype.RAR, &mediatype.JSON, &mediatype.Text, &mediatype.XML) {
		return true
	}
	_, generic := genericHTTPContentTypes[strings.ToLower(mt.Type+"/"+mt.SubType)]
	return generic
}

func isZIPBytes(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	sig := string(b[:4])
	return sig == "PK\x03\x04" || sig == "PK\x05\x06"
}

func isRARBytes(b []byte) bool {
	return bytes.HasPrefix(b, []byte("Rar!\x1a\x07\x01\x00")) || bytes.HasPrefix(b, []byte("Rar!\x1a\x07\x00"))
}

func (a *HTTPAsset) sniff(ctx context.Context, mediaTypes, exts []string) *mediatype.MediaType {
	if !a.hasStart {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.url.String(), nil)
		if err != nil {
			return nil
		}
		resp, err := a.client.Do(req)
		if err != nil {
			return nil
		}
		if resp.StatusCode == http.StatusOK {
			a.readStart(resp)
		}
		_ = resp.Body.Close()
	}
	if !a.hasStart {
		return nil
	}
	if isZIPBytes(a.start) {
		if a.startComplete {
			if mt := mediatype.OfBytes(ctx, a.start, mediaTypes, exts, mediatype.Sniffers); mt != nil {
				return mt
			}
		}
		return &mediatype.ZIP
	}
	if isRARBytes(a.start) {
		if a.startComplete {
			if mt := mediatype.OfBytes(ctx, a.start, mediaTypes, exts, mediatype.Sniffers); mt != nil {
				return mt
			}
		}
		return &mediatype.RAR
	}
	if a.manifest != nil {
		return mediatype.OfBytes(ctx, a.manifest, mediaTypes, exts, mediatype.Sniffers)
	}
	size := a.contentLength
	if size <= 0 {
		size = -1
	}
	return mediatype.OfBytesPrefix(ctx, a.start, size, mediaTypes, exts, mediatype.Sniffers)
}

// MediaType implements PublicationAsset
func (a *HTTPAsset) MediaType(ctx context.Context) mediatype.MediaType {
	if a.mediatype == nil {
		if a.knownMediaType != nil {
			a.mediatype = a.knownMediaType
		} else if err := a.probe(ctx); err == nil {
			var mediaTypes, exts []string
			if a.contentType != "" {
				mediaTypes = []string{a.contentType}
			}
			if ext := a.url.Extension(); ext != "" {
				exts = []string{ext}
			}
			mt := mediatype.Of(mediaTypes, exts, mediatype.Sniffers)
			if tellsNothing(mt) {
				if sniffed := a.sniff(ctx, mediaTypes, exts); sniffed != nil {
					mt = sniffed
				}
			}
			a.mediatype = mt
		}
		if a.mediatype == nil { // Still nothing found
			a.mediatype = &mediatype.Binary
		}
	}
	return *a.mediatype
}

// Location implements RelativePublicationAsset
func (a *HTTPAsset) Location() url.URL {
	return a.url
}

// CreateRelativeFetcher implements RelativePublicationAsset
func (a *HTTPAsset) CreateRelativeFetcher(ctx context.Context, root url.URL) (fetcher.Fetcher, error) {
	u, ok := root.(url.AbsoluteURL)
	if !ok || !u.IsHTTP() {
		return nil, errors.New("root of an HTTP asset must be an absolute HTTP(S) URL")
	}
	return fetcher.NewHTTPFetcher("", a.client, u), nil
}

// CreateFetcher implements PublicationAsset
func (a *HTTPAsset) CreateFetcher(ctx context.Context, dependencies Dependencies, credentials string) (fetcher.Fetcher, error) {
	// We can't determine if the provided path is a directory or not unless it ends in a "/"
	// because we can't expect HTTP servers to be listing directory indexes, and even then we
	// couldn't distinguish between a directory listing and a file. So no "/" is always a file.
	isDir := strings.HasSuffix(a.url.Path(), "/")

	if isDir || !a.MediaType(ctx).IsArchive() {
		base := ""
		if !isDir {
			if err := a.probe(ctx); err != nil {
				return nil, err
			}
			base = a.Name()
		}
		hf := fetcher.NewHTTPFetcher(base, a.client, a.url)
		if !isDir && a.manifest != nil {
			hf.PreloadBytes(a.manifest)
			a.manifest = nil
		}
		return hf, nil
	} else {
		factory, ok := dependencies.ArchiveFactory.(archive.SchemeSpecificArchiveFactory)
		if !ok {
			// It's not possible to determine if the factory actually supports archives through HTTP
			return nil, errors.New("provided ArchiveFactory does not implement SchemeSpecificArchiveFactory")
		}
		if !factory.CanOpen(url.SchemeHTTP) && !factory.CanOpen(url.SchemeHTTPS) {
			return nil, errors.New("provided ArchiveFactory does not support HTTP or HTTPS scheme")
		}
		arc, err := dependencies.Open(ctx, a.url, "")
		if err != nil {
			return nil, err
		}
		if a.knownMediaType == nil && (a.mediatype == nil || a.mediatype.Equal(&mediatype.ZIP) || a.mediatype.Equal(&mediatype.RAR)) {
			if sniffed := mediatype.OfArchive(ctx, arc, mediatype.Sniffers); sniffed != nil {
				a.mediatype = sniffed
			}
		}
		return fetcher.NewArchiveFetcher(arc), nil
	}
}
