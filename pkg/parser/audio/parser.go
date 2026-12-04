package audio

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/parser"
	"github.com/readium/go-toolkit/pkg/pub"
)

// Handles parsing of audiobooks from an unstructured archive format containing audio files, such as ZAB (Zipped Audio Book) or a simple ZIP.
// It can also work for a standalone audio file.
type AudioParser struct {
	rich bool // Whether to attempt extraction of metadata (duration, cover etc.) from the audio files

	// skipEmbeddedChapters disables building the table of contents from chapter
	// markers embedded in the audio files. Extracting them can be expensive on
	// remote sources — some files scatter chapter title samples throughout the
	// stream, costing one range request each — so callers that prioritize fast
	// opening can turn it off. A playlist or per-file titles are still used.
	skipEmbeddedChapters bool

	// cacheBlockSize sets the granularity (in bytes) of the per-file read cache
	// used while probing. Zero means the default. Larger blocks make fewer, bigger
	// range requests; smaller blocks transfer less for scattered reads.
	cacheBlockSize int

	// concurrency caps how many audio files are probed in parallel, and how many
	// parallel reads are used within a file (e.g. fetching scattered chapter
	// samples). Zero means the default. Higher values hide more per-file latency
	// on remote sources at the cost of more in-flight requests.
	concurrency int

	// retainCache keeps the blocks fetched while probing attached to the
	// publication, so serving the audio files can answer those byte ranges from
	// memory. See WithRetainedCache.
	retainCache bool
}

// Option configures an AudioParser.
type Option func(*AudioParser)

// WithoutEmbeddedChapters disables extracting the table of contents from chapter
// markers embedded in the audio files (e.g. an MP4 chapter track or Vorbis
// CHAPTER comments). This avoids the extra reads they require; the TOC then
// comes from a playlist or per-file titles when available.
func WithoutEmbeddedChapters() Option {
	return func(p *AudioParser) { p.skipEmbeddedChapters = true }
}

// WithCacheBlockSize sets the block size (in bytes) of the per-file read cache
// used while probing audio files for rich metadata. The default is 256 KiB. A
// value <= 0 is ignored and keeps the default. Larger blocks coalesce more reads
// into each range request (fewer requests, more bytes); smaller blocks transfer
// less when reads are scattered.
func WithCacheBlockSize(size int) Option {
	return func(p *AudioParser) {
		if size > 0 {
			p.cacheBlockSize = size
		}
	}
}

// WithConcurrency sets how many audio files are probed in parallel while
// extracting rich metadata, and also bounds the parallel reads used within a
// single file (e.g. fetching the scattered chapter-title samples of an MP4
// chapter track). The default is 8. A value <= 0 is ignored and keeps the
// default. Use 1 to probe and read fully sequentially. Note that both levels
// can be in flight at once, so the worst-case number of concurrent requests is
// roughly the square of this value.
func WithConcurrency(n int) Option {
	return func(p *AudioParser) {
		if n > 0 {
			p.concurrency = n
		}
	}
}

// WithRetainedCache keeps the read-cache blocks fetched while probing attached
// to the parsed publication, so that serving its audio files answers those
// byte ranges — and the resources' lengths — from memory instead of new remote
// requests. Chapter-title samples are also pulled through the block cache
// (costing up to one block of extra transfer per chapter while parsing).
//
// The retained ranges — container headers and chapter samples — are exactly
// what a browser's demuxer requests before starting playback of an M4B, so
// this trades a slightly more expensive parse for a much faster time to first
// audio. Recommended when the publication is opened once and served many
// times (e.g. an HTTP streamer in front of remote storage); wasteful for
// one-shot parsing, and unnecessary for local files. The retained cache has a 64 MiB publication budget.
func WithRetainedCache() Option {
	return func(p *AudioParser) { p.retainCache = true }
}

func NewParser() AudioParser {
	return AudioParser{}
}

// NewRichParser adds best-effort metadata to the reading order. Each track has
// a 32 MiB probe I/O budget. Individual tags are limited to 8 MiB and chapter
// sample payloads to 4 MiB per track. Rich tables of contents are limited to
// 16,384 entries, with a 16 MiB text budget. Tracks remain available for playback
// when optional metadata exceeds these limits.
func NewRichParser(opts ...Option) AudioParser {
	p := AudioParser{rich: true}
	for _, opt := range opts {
		opt(&p)
	}
	return p
}

// ErrNoAudioFile is returned by [AudioParser.Parse], and wrapped by the
// streamer, when an asset told to be a ZAB holds no audio file. Test for it
// with [errors.Is].
var ErrNoAudioFile = errors.New("no audio file found in the publication")

// Parse implements PublicationParser
func (p AudioParser) Parse(ctx context.Context, asset asset.PublicationAsset, fetcher fetcher.Fetcher) (*pub.Builder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	isZAB := asset.MediaType(ctx).Equal(&mediatype.ZAB)
	links, err := fetcher.Links(ctx)
	if err != nil {
		if isZAB {
			return nil, err
		}
		return nil, ctx.Err()
	}
	if !p.accepts(ctx, asset, links) {
		return nil, ctx.Err()
	}

	readingOrder := make(manifest.LinkList, 0, len(links))
	paths := make([]string, 0, len(links))
	for _, link := range links {
		u := link.URL(nil, nil)
		if u == nil {
			continue
		}
		path := u.Path()

		// Filter out all irrelevant files
		if extensions.IsHiddenOrThumbs(path) || !isAudioFile(path) {
			continue
		}
		readingOrder = append(readingOrder, link)
		paths = append(paths, path)
	}

	if len(readingOrder) == 0 {
		return nil, ErrNoAudioFile
	}

	// Sort in natural order of the decoded paths, so that "Track 2.mp3" comes
	// before "Track 10.mp3". Each path is taken once, rather than at every comparison.
	extensions.SortByPath(readingOrder, paths)

	// Try to figure out the publication's title
	title := parser.GuessPublicationTitleFromLinks(links)
	if title == "" {
		title = asset.Name()
	}

	man := manifest.Manifest{
		Context: manifest.Strings{manifest.WebpubManifestContext},
		Metadata: manifest.Metadata{
			Type:           "http://schema.org/Audiobook",
			LocalizedTitle: manifest.NewLocalizedStringFromString(title),
			ConformsTo:     manifest.Profiles{manifest.ProfileAudiobook},
		},
		ReadingOrder: readingOrder,
	}

	serviceFactories := map[pub.ServiceName]pub.ServiceFactory{}

	// When rich parsing is enabled, probe the audio files for durations,
	// bitrates, embedded metadata, a cover and a table of contents.
	if p.rich {
		coverFactory, caches := p.enrich(ctx, fetcher, links, &man, maxRetainedBytes, maxPublicationText)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if coverFactory != nil {
			serviceFactories[pub.CoverService_Name] = coverFactory
		}
		if len(caches) > 0 {
			// Serve the byte ranges fetched while probing from memory.
			fetcher = &cacheFetcher{Fetcher: fetcher, caches: caches}
		}
	}

	var builder *pub.ServicesBuilder
	if len(serviceFactories) > 0 {
		builder = pub.NewServicesBuilder(serviceFactories)
	}
	return pub.NewBuilder(man, fetcher, builder), nil
}

var allowed_extensions_audio_extra = map[string]struct{}{
	"asx": {}, "bio": {}, "m3u": {}, "m3u8": {}, "pla": {}, "pls": {},
	"smil": {}, "txt": {}, "vlc": {}, "wpl": {}, "xspf": {}, "zpl": {},
	"cue": {}, "log": {},
}
var allowed_extensions_audio = map[string]struct{}{
	"aac": {}, "aiff": {}, "aif": {}, "aifc": {}, "alac": {}, "flac": {},
	"m4a": {}, "m4b": {}, "mp3": {}, "mp4": {}, "m4r": {}, "m4p": {},
	"ogg": {}, "oga": {}, "mogg": {}, "opus": {}, "wav": {}, "wave": {},
	"webm": {},
}

func audioFileExtension(path string) string {
	return strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
}

func isAudioFile(path string) bool {
	_, ok := allowed_extensions_audio[audioFileExtension(path)]
	return ok
}

func (p AudioParser) accepts(ctx context.Context, asset asset.PublicationAsset, links manifest.LinkList) bool {
	mt := asset.MediaType(ctx)
	if mt.Equal(&mediatype.ZAB) {
		return true
	}
	if mt.Equal(&mediatype.CBZ) || mt.Equal(&mediatype.CBR) {
		return false
	}
	hasAudio := false
	for _, link := range links {
		u := link.URL(nil, nil)
		if u == nil {
			continue
		}
		path := u.Path()

		if extensions.IsHiddenOrThumbs(path) {
			continue
		}
		if link.MediaType != nil && link.MediaType.IsBitmap() {
			continue
		}
		fext := audioFileExtension(path)
		if _, ok := allowed_extensions_audio[fext]; ok {
			hasAudio = true
			continue
		}
		if _, ok := allowed_extensions_audio_extra[fext]; !ok {
			return false
		}
	}
	return hasAudio
}
