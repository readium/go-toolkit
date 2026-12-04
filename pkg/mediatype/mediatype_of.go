package mediatype

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/readium/go-toolkit/pkg/archive"
)

// The default sniffers provided by Readium 2 to resolve a [MediaType].
// You can register additional sniffers globally by modifying this list.
// The sniffers order is important, because some formats are subsets of other formats.
var Sniffers = []Sniffer{
	SniffEPUB,
	SniffLPF,
	// SniffOPDS must come before SniffWebpub: an OPDS 2 publication is a RWPM with
	// acquisition links, which the WebPub content heuristics would otherwise claim.
	SniffOPDS,
	SniffLCPLicense,
	// SniffWebpub must come before SniffArchive: a package containing a RWPM manifest.json
	// could otherwise be claimed as a CBZ or ZAB by the archive content heuristics.
	SniffWebpub,
	SniffArchive,
	SniffPDF,
	SniffXHTML,
	SniffHTML,
	SniffBitmap,
	SniffAudio,
	SniffW3CWPUB,
	// Note SniffKnown and SniffSystem aren't here!
}

// Resolves a media type from a sniffer context.
// Sniffing a media type is done in two rounds, because we want to give an opportunity to all
// sniffers to return a [MediaType] quickly before inspecting the content itself:
// - Light Sniffing checks only the provided file extension or media type hints.
// - Heavy Sniffing reads the bytes to perform more advanced sniffing.
func sniffHints(ctx context.Context, mediaTypes []string, fileExtensions []string, sniffers []Sniffer) *MediaType {
	// Light sniffing with only media type hints
	if len(mediaTypes) > 0 {
		context := SnifferContext{
			mediaTypes: mediaTypes,
		}
		for _, sniffer := range sniffers {
			mediaType := sniffer(ctx, context)
			if mediaType != nil {
				return mediaType
			}
		}
	}

	// Light sniffing with both media type hints and file extensions
	if len(fileExtensions) > 0 {
		context := SnifferContext{
			mediaTypes:     mediaTypes,
			fileExtensions: fileExtensions,
		}
		for _, sniffer := range sniffers {
			mediaType := sniffer(ctx, context)
			if mediaType != nil {
				return mediaType
			}
		}
	}
	return nil
}

func of(ctx context.Context, content SnifferContent, mediaTypes []string, fileExtensions []string, sniffers []Sniffer) *MediaType {
	return ofWithArchiveFactory(ctx, content, nil, mediaTypes, fileExtensions, sniffers)
}

func ofWithArchiveFactory(ctx context.Context, content SnifferContent, factory archive.ArchiveFactory, mediaTypes []string, fileExtensions []string, sniffers []Sniffer) *MediaType {
	if mt := sniffHints(ctx, mediaTypes, fileExtensions, sniffers); mt != nil {
		return mt
	}

	// Heavy sniffing
	if content != nil {
		context := SnifferContext{
			content:        content,
			mediaTypes:     mediaTypes,
			fileExtensions: fileExtensions,
			archiveFactory: factory,
			memo:           &contentMemo{},
		}
		// Open the archive (if the content is one) up front, so the sniffers that
		// inspect archive entries share a single handle through the memoized context
		// instead of each reopening and leaking it. It's closed once sniffing is done.
		_, _ = context.ContentAsArchive(ctx)
		defer context.Close()
		for _, sniffer := range sniffers {
			mediaType := sniffer(ctx, context)
			if mediaType != nil {
				return mediaType
			}
		}
	}

	context := SnifferContext{
		content:        content,
		mediaTypes:     mediaTypes,
		fileExtensions: fileExtensions,
	}

	// Check if the media type is within the well-known list
	// Note: This is done after the heavy sniffing of the provided [sniffers], because
	// otherwise it will detect JSON, XML or ZIP formats before we have a chance of sniffing
	// their content (for example, for RWPM).
	if c := SniffKnown(context); c != nil {
		return c
	}

	// Falls back on the system-wide registered media types.
	if c := SniffSystem(context); c != nil {
		return c
	}

	// If nothing else worked, we try to parse the first valid media type hint.
	for _, mediaType := range mediaTypes {
		if mediaType == "" {
			continue // Blank mediatype
		}
		mt, err := New(mediaType, "", "")
		if err == nil {
			return &mt
		}
	}

	return nil
}

// OfHints resolves a format from media type hints and file extensions alone,
// running only the light round of sniffing that [OfFile] and [OfBytes] begin
// with (without falling back on well-known or system-wide types).
func OfHints(mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	return sniffHints(context.Background(), mediaTypes, extensions, sniffers)
}

// Resolves a format from a list of mediatypes, list of extensions, and list of sniffers
func Of(mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	return of(context.Background(), nil, mediaTypes, extensions, sniffers)
}

func OfStringAndExtension(mediaType string, extension string) *MediaType {
	return of(context.Background(), nil, []string{mediaType}, []string{extension}, Sniffers)
}

// Resolves a format from a single mediaType string
func OfString(mediaType string) *MediaType {
	return of(context.Background(), nil, []string{mediaType}, nil, Sniffers)
}

// Resolves a format from a single file extension
func OfExtension(extension string) *MediaType {
	return of(context.Background(), nil, nil, []string{extension}, Sniffers)
}

// Resolves a format from a file
func OfFile(ctx context.Context, file fs.File, mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	return OfFileWithArchiveFactory(ctx, file, nil, mediaTypes, extensions, sniffers)
}

// OfFileWithArchiveFactory resolves a format from a file, like [OfFile], opening
// it with factory when the sniffers inspect it as an archive.
func OfFileWithArchiveFactory(ctx context.Context, file fs.File, factory archive.ArchiveFactory, mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	if file != nil {
		var ext string
		if of, ok := file.(*os.File); ok {
			ext = filepath.Ext(of.Name())
		} else {
			stat, err := file.Stat()
			if err == nil {
				ext = filepath.Ext(stat.Name())
			}
		}

		if ext != "" {
			ext = ext[1:] // Remove the leading "."
			if extensions == nil {
				extensions = []string{ext}
			} else {
				extensions = append(extensions, ext)
			}
		}
	}

	return ofWithArchiveFactory(ctx, NewSnifferFileContent(file), factory, mediaTypes, extensions, sniffers)
}

// Resolves a format from a file, and nothing else
func OfFileOnly(ctx context.Context, file fs.File) *MediaType {
	return OfFile(ctx, file, nil, nil, Sniffers)
}

// Resolves a format from bytes, e.g. from an HTTP response.
func OfBytes(ctx context.Context, bytes []byte, mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	return of(ctx, NewSnifferBytesContent(bytes), mediaTypes, extensions, sniffers)
}

// OfBytesWithArchiveFactory resolves a format from bytes, like [OfBytes], opening
// them with factory when the sniffers inspect them as an archive.
func OfBytesWithArchiveFactory(ctx context.Context, bytes []byte, factory archive.ArchiveFactory, mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	return ofWithArchiveFactory(ctx, NewSnifferBytesContent(bytes), factory, mediaTypes, extensions, sniffers)
}

// OfBytesPrefix resolves a format from the first bytes of a content of the
// given size (or -1 when unknown). Bytes shorter than the content are never
// opened as an archive, since a ZIP directory is at the end.
func OfBytesPrefix(ctx context.Context, bytes []byte, size int64, mediaTypes []string, extensions []string, sniffers []Sniffer) *MediaType {
	content := NewSnifferBytesContent(bytes)
	content.prefix = size != int64(len(bytes))
	return of(ctx, content, mediaTypes, extensions, sniffers)
}

// OfArchive classifies an already-opened archive without closing it.
func OfArchive(ctx context.Context, a archive.Archive, sniffers []Sniffer) *MediaType {
	if a == nil {
		return nil
	}
	sc := SnifferContext{
		memo:                    &contentMemo{},
		_contentAsArchive:       a,
		_loadedContentAsArchive: true,
		_ownsArchive:            false,
	}
	for _, sniffer := range sniffers {
		if mt := sniffer(ctx, sc); mt != nil {
			return mt
		}
	}
	return nil
}

// Resolves a format from bytes, e.g. from an HTTP response, and nothing else
func OfBytesOnly(ctx context.Context, bytes []byte) *MediaType {
	return of(ctx, NewSnifferBytesContent(bytes), nil, nil, Sniffers)
}
