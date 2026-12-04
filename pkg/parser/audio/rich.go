package audio

import (
	"context"
	"errors"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/pub"
	"golang.org/x/sync/errgroup"
)

// defaultProbeConcurrency bounds how many reading-order files are probed in
// parallel by default. Probing is I/O-bound (range requests to a remote source
// or archive), so a small amount of concurrency hides per-file latency without
// flooding the backend with requests.
const defaultProbeConcurrency = 8

// enrich performs the rich-parsing pass over an audiobook: it probes every
// reading-order resource for its duration and bitrate, extracts publication
// metadata (and a cover) from the first audio file, and builds a table of
// contents. It mutates m in place and returns a cover service factory (or nil
// when no cover was found), plus — when the parser retains probe caches — the
// per-HREF caches to attach to the publication.
func (p AudioParser) enrich(ctx context.Context, fetch fetcher.Fetcher, links manifest.LinkList, m *manifest.Manifest, cacheLeft int64, textLeft int) (pub.ServiceFactory, map[string]*retainedCache) {
	var firstTags *audioTags
	var totalDuration float64
	var embeddedChapters manifest.LinkList

	readingOrder := m.ReadingOrder

	concurrency := p.concurrency
	if concurrency <= 0 {
		concurrency = defaultProbeConcurrency
	}
	var caches map[string]*retainedCache
	// Merge bounded batches in reading order. This also makes admission to the
	// publication-wide budgets deterministic regardless of worker completion order.
	for begin := 0; begin < len(readingOrder) && ctx.Err() == nil; {
		count := min(concurrency, len(readingOrder)-begin)
		items := make([]probedItem, count)
		var g errgroup.Group
		for j := range items {
			if ctx.Err() != nil {
				break
			}
			i := begin + j
			link := readingOrder[i]
			res := fetch.Get(ctx, link) // Fetchers may require serial Get calls.
			g.Go(func() error {
				items[j] = p.probeItem(ctx, res, link, i == 0, concurrency, p.retainCache && cacheLeft > 0)
				return nil
			})
		}
		_ = g.Wait()
		for j, item := range items {
			i := begin + j
			link := &readingOrder[i]
			if i == 0 {
				firstTags = item.tags
			}
			if len(item.title) <= textLeft && item.title != "" {
				link.Title = item.title
				textLeft -= len(item.title)
			}
			if item.probe.Duration > 0 {
				link.Duration = item.probe.Duration
				totalDuration += link.Duration
			}
			if item.probe.Bitrate > 0 {
				link.Bitrate = item.probe.Bitrate
			}
			hrefLen := len(link.Href.String())
			for _, ch := range item.probe.Chapters {
				cost := len(ch.Title) + hrefLen
				if len(embeddedChapters) >= maxChapters || cost > textLeft {
					break
				}
				embeddedChapters = append(embeddedChapters, chapterLink(*link, ch.Title, ch.Start))
				textLeft -= cost
			}
			if item.cache != nil && item.cacheBytes <= cacheLeft {
				if caches == nil {
					caches = make(map[string]*retainedCache)
				}
				caches[link.Href.String()] = item.cache
				cacheLeft -= item.cacheBytes
			}
		}
		begin += count
	}
	m.ReadingOrder = readingOrder

	if positiveFinite(totalDuration) > 0 {
		d := totalDuration
		m.Metadata.Duration = &d
	}

	if ctx.Err() != nil {
		return nil, nil
	}
	applyTagsToMetadata(&m.Metadata, firstTags)

	// Table of contents priority: a playlist file wins over embedded chapters,
	// which in turn win over a flat per-file listing.
	if toc := playlistTOC(ctx, fetch, links, readingOrder); len(toc) > 0 {
		m.TableOfContents = toc
	} else if len(embeddedChapters) > 0 {
		m.TableOfContents = embeddedChapters
	} else if toc := perFileTOC(readingOrder); len(toc) > 0 {
		m.TableOfContents = toc
	}

	if firstTags != nil {
		return coverServiceFactory(ctx, firstTags.Picture), caches
	}
	return nil, caches
}

const (
	maxRetainedBytes   = 64 << 20 // cached audio blocks per publication
	maxPublicationText = 16 << 20 // retained track and chapter text
	maxChapters        = 16_384
)

// probedItem retains full publication tags only for the first track.
type probedItem struct {
	title      string
	cacheBytes int64
	tags       *audioTags
	probe      probeResult
	cache      *retainedCache // Blocks fetched while probing, when retention is enabled
}

// probeItem reads the tags and probes the duration/bitrate/chapters
// of a single reading-order resource, always releasing the resource handle.
// concurrency bounds the parallel reads used within the file (e.g. fetching
// scattered chapter samples).
//
// All reads go through a per-file block cache so that the tag and duration
// passes — which perform many small, overlapping reads of the header region —
// coalesce into a handful of range requests rather than one request each. This
// matters most for remote sources (HTTP, S3) and ZIP archives.
func (p AudioParser) probeItem(ctx context.Context, res fetcher.Resource, link manifest.Link, first bool, concurrency int, retain bool) probedItem {
	defer res.Close()
	if ctx.Err() != nil {
		return probedItem{}
	}
	size, err := res.Length(ctx)
	if err != nil {
		size = -1
	}
	if size == 0 {
		return probedItem{}
	}
	cached := newReadCache(res, size, int64(p.cacheBlockSize), retain)
	tags := readAudioTags(ctx, cached, size)
	item := probedItem{probe: probeAudioFile(ctx, cached, size, link, tags, !p.skipEmbeddedChapters, concurrency)}
	if tags != nil {
		item.title = strings.Clone(tags.Title)
		if first {
			tags.Raw = nil
			item.tags = tags
		}
	}
	if retain {
		item.cache = cached.snapshot()
		if item.cache != nil {
			// Include storage for map entries, significant at small block sizes.
			item.cacheBytes = cached.fetched.Load() + 64*int64(len(item.cache.blocks)) + 256
		}
	}
	return item
}

// playlistTOC looks for the first parseable playlist file in the publication and
// converts it into a table of contents whose entries map to the reading order.
func playlistTOC(ctx context.Context, fetch fetcher.Fetcher, links manifest.LinkList, readingOrder manifest.LinkList) manifest.LinkList {
	type playlistCandidate struct {
		link manifest.Link
		href string
		ext  string
	}
	var playlists []playlistCandidate
	for _, l := range links {
		switch ext := linkExtension(l); ext {
		case "pls", "m3u", "m3u8", "cue", "xspf":
			playlists = append(playlists, playlistCandidate{link: l, href: l.Href.String(), ext: ext})
		}
	}
	if len(playlists) == 0 {
		return nil
	}
	sort.Slice(playlists, func(i, j int) bool {
		return playlists[i].href < playlists[j].href
	})

	tracks := indexPlaylistTracks(readingOrder)
	budget := int64(maxPlaylistSize)
	for _, pl := range playlists {
		if ctx.Err() != nil || budget <= 0 {
			return nil
		}
		content, n := readResource(ctx, fetch, pl.link, budget)
		budget -= n
		if content == nil {
			continue
		}
		entries := parsePlaylist(pl.ext, content)
		if len(entries) == 0 {
			continue
		}
		if toc := tracks.toc(entries, pl.link.URL(nil, nil).Path()); len(toc) > 0 {
			return toc
		}
	}
	return nil
}

// maxPlaylistSize is the size limit of the playlists read to build a table of
// contents, which take a few bytes per track.
const maxPlaylistSize = 4 << 20 // 4 MiB

// readResource reads the full content of a link's playlist up to limit, always
// releasing the resource handle (even on a read error or panic), and returns
// the bytes charged against the playlist budget.
func readResource(ctx context.Context, fetch fetcher.Fetcher, link manifest.Link, limit int64) ([]byte, int64) {
	res := fetch.Get(ctx, link)
	defer res.Close()
	if n, err := res.Length(ctx); err == nil && n > maxPlaylistSize {
		return nil, 0
	}
	content, err := fetcher.ReadResourceUpTo(ctx, res, limit)
	if err != nil {
		if errors.Is(err, fetcher.ErrResourceTooLarge) {
			return nil, limit
		}
		return nil, 0
	}
	return content, int64(len(content))
}

type playlistTracks struct {
	order          manifest.LinkList
	byPath, byName map[string]int
}

func indexPlaylistTracks(readingOrder manifest.LinkList) playlistTracks {
	tracks := playlistTracks{order: readingOrder, byPath: make(map[string]int, len(readingOrder)), byName: make(map[string]int, len(readingOrder))}
	for i, l := range readingOrder {
		u := l.URL(nil, nil)
		tracks.byPath[path.Clean(u.Path())] = i
		name := strings.ToLower(u.Filename())
		if _, exists := tracks.byName[name]; exists {
			tracks.byName[name] = -1
		} else {
			tracks.byName[name] = i
		}
	}
	return tracks
}

// Resolve relative to the playlist first. A unique basename also resolves
// tracks in playlists exported with machine-specific directories.
func (tracks playlistTracks) toc(entries []playlistEntry, playlistPath string) manifest.LinkList {
	var toc manifest.LinkList
	textLeft := maxPublicationText
	for _, e := range entries {
		p := playlistPathValue(e.Path)
		resolved := path.Clean(p)
		if !path.IsAbs(p) {
			resolved = path.Join(path.Dir(playlistPath), p)
		}
		i, ok := tracks.byPath[resolved]
		if !ok {
			i, ok = tracks.byName[strings.ToLower(path.Base(p))]
		}
		if !ok || i < 0 {
			continue
		}
		l := tracks.order[i]
		title := e.Title
		if title == "" {
			title = l.Title
		}
		cost := len(l.Href.String()) + len(title)
		if len(toc) >= maxChapters || cost > textLeft {
			break
		}
		textLeft -= cost
		toc = append(toc, chapterLink(l, title, e.Start))
	}
	return toc
}

// playlistPathValue decodes playlist paths, including Windows separators.
func playlistPathValue(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	return p
}

// perFileTOC builds a flat table of contents with one entry per reading-order
// resource. It is used as a last resort when no playlist or embedded chapters
// are available, and only when there is more than one titled resource.
func perFileTOC(readingOrder manifest.LinkList) manifest.LinkList {
	if len(readingOrder) < 2 {
		return nil
	}
	titled := false
	for _, l := range readingOrder {
		if l.Title != "" {
			titled = true
			break
		}
	}
	if !titled {
		return nil
	}

	toc := make(manifest.LinkList, 0, min(len(readingOrder), maxChapters))
	left := maxPublicationText
	for _, l := range readingOrder {
		title := l.Title
		if title == "" {
			title = l.URL(nil, nil).Filename()
		}
		cost := len(title) + len(l.Href.String())
		if len(toc) >= maxChapters || cost > left {
			break
		}
		left -= cost
		toc = append(toc, chapterLink(l, title, 0))
	}
	return toc
}
