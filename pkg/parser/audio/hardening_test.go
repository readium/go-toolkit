package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"math"
	"slices"
	"strings"
	"testing"

	mp4 "github.com/abema/go-mp4"
	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	imageparser "github.com/readium/go-toolkit/pkg/parser/image"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func audioLink(href string) manifest.Link {
	return manifest.Link{Href: manifest.MustNewHREFFromString(href, false)}
}

func TestPlaylistResolvesRelativePathsBeforeUniqueBasenames(t *testing.T) {
	tracks := manifest.LinkList{audioLink("Disc%201/01.mp3"), audioLink("Disc%202/01.mp3"), audioLink("Disc%202/02.mp3")}
	entries := []playlistEntry{{Path: "01.mp3"}, {Path: "../Disc%202/01.mp3"}, {Path: "old/01.mp3"}, {Path: "old/02.mp3"}}
	toc := indexPlaylistTracks(tracks).toc(entries, "Disc 1/list.m3u")
	assert.Equal(t, []string{"Disc%201/01.mp3", "Disc%202/01.mp3", "Disc%202/02.mp3"}, hrefs(toc))
}

func hrefs(links manifest.LinkList) []string {
	var out []string
	for _, link := range links {
		out = append(out, link.Href.String())
	}
	return out
}

func TestPLSOrdersOnlyPositivePopulatedIndices(t *testing.T) {
	entries := parsePLS([]byte("File9000=b.mp3\nTitle9000=Later\nFile-1=ignored\nFile0=ignored\nFile2=a.mp3"))
	assert.Equal(t, []playlistEntry{{Path: "a.mp3"}, {Path: "b.mp3", Title: "Later"}}, entries)
}

func TestXSPFDepthLimitIncludesTrackExtensions(t *testing.T) {
	const prefix = "<playlist><trackList><track><location>01.mp3</location>"
	const suffix = "</track></trackList></playlist>"
	book := func(depth int) []byte {
		return []byte(prefix + strings.Repeat("<extension>", depth) + strings.Repeat("</extension>", depth) + suffix)
	}
	assert.Equal(t, []playlistEntry{{Path: "01.mp3"}}, parseXSPF(book(125)))
	assert.Empty(t, parseXSPF(book(126)))
}

func TestMP4BoxesStayInsideParent(t *testing.T) {
	box := func(n uint64) mp4Box {
		header := binary.BigEndian.AppendUint32(nil, 1)
		header = append(header, "free"...)
		header = binary.BigEndian.AppendUint64(header, n)
		res, size := bytesResource(header)
		return mp4Box{ctx: t.Context(), res: res, end: size}
	}
	for _, size := range []uint64{0, 8, 15, 17, math.MaxUint64} {
		assert.Nil(t, box(size).child("free").res)
	}
	assert.NotNil(t, box(16).child("free").res)
}

func TestChapterSamplesUseBothTableAndResourceBounds(t *testing.T) {
	mapping := []mp4.StscEntry{{FirstChunk: 1, SamplesPerChunk: 2}, {FirstChunk: 2, SamplesPerChunk: 1}}
	sizes := []uint32{3, 2, 6}
	assert.Equal(t, []uint64{2, 5, 10}, sampleOffsets(sizes, []uint64{2, 10}, mapping, 16))
	assert.Nil(t, sampleOffsets(sizes, []uint64{2, 11}, mapping, 16))
	assert.Nil(t, sampleOffsets(sizes[:2], []uint64{2, 10}, mapping, 16))
	assert.Nil(t, sampleOffsets(sizes, []uint64{2, 10}, []mp4.StscEntry{mapping[1], mapping[0]}, 16))
	assert.Nil(t, sampleOffsets([]uint32{maxChapterBytes, 2, 2}, []uint64{0, 8}, mapping, maxChapterBytes+4))
}

func TestChapterReadsShareProbeBudget(t *testing.T) {
	for _, retain := range []bool{false, true} {
		src := &servedResource{data: []byte("book\x00\x01A")}
		cache := newReadCache(src, int64(len(src.data)), 4, retain)
		cache.fetched.Store(maxProbeBytes)
		assert.Equal(t, []string{""}, readChapterTitles(t.Context(), cache, []uint64{4}, []uint32{3}, 1))
		reads, _, _ := src.counts()
		assert.Zero(t, reads)
		cache.fetched.Store(maxProbeBytes - 3)
		assert.Equal(t, []string{"A"}, readChapterTitles(t.Context(), cache, []uint64{4}, []uint32{3}, 1))
		assert.EqualValues(t, maxProbeBytes, cache.fetched.Load())
	}
}

func TestMP4DurationWithUnknownLength(t *testing.T) {
	var payload bytes.Buffer
	_, err := mp4.Marshal(&payload, &mp4.Mvhd{Timescale: 1000, DurationV0: 2500}, mp4.Context{})
	require.NoError(t, err)
	res, _ := bytesResource(testMP4Box("moov", testMP4Box("mvhd", payload.Bytes())))
	cache := newReadCache(res, -1, 0, false)
	duration, chapters := probeMP4(t.Context(), cache, -1, true, 1)
	assert.Equal(t, 2.5, duration)
	assert.Empty(t, chapters)
}

func TestCacheBoundsAndReadBudget(t *testing.T) {
	res, size := bytesResource([]byte("01234567"))
	rc := newReadCache(res, size, 4, true)
	_, err := rc.Read(t.Context(), 0, 3)
	require.Nil(t, err)
	for _, start := range []int64{size, size + 1, math.MaxInt64} {
		b, ok := rc.cachedSlice(start, start)
		require.True(t, ok)
		assert.Empty(t, b)
	}
	rc.fetched.Store(maxProbeBytes)
	_, err = rc.Read(t.Context(), 4, 7)
	require.NotNil(t, err)
	assert.ErrorIs(t, err, errProbeBudget)
	b, err := rc.Read(t.Context(), 0, 2)
	require.Nil(t, err)
	assert.Equal(t, []byte("012"), b)
}

func TestCoverServiceUsesRasterFormat(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 5))))
	pic := &tag.Picture{Data: buf.Bytes(), MIMEType: "text/plain", Ext: "unknown"}
	factory := coverServiceFactory(t.Context(), pic)
	require.NotNil(t, factory)
	link := factory(pub.Context{}, false).Links()[0]
	assert.Equal(t, coverHref+".png", link.Href.String())
	assert.Equal(t, &mediatype.PNG, link.MediaType)
	assert.EqualValues(t, 3, link.Width)
	assert.EqualValues(t, 5, link.Height)
	pic.Data = []byte("book cover")
	pic.MIMEType = "image/png"
	assert.Nil(t, coverServiceFactory(t.Context(), pic))
}

func TestVorbisFieldsAreBoundedByTheirBlock(t *testing.T) {
	be := binary.BigEndian
	picture := make([]byte, 4)
	picture = be.AppendUint32(picture, 9)
	picture = append(picture, "image/png"...)
	picture = be.AppendUint32(picture, 0)
	picture = append(picture, make([]byte, 16)...)
	picture = be.AppendUint32(picture, 3)
	picture = append(picture, 1, 2, 3)
	require.Equal(t, []byte{1, 2, 3}, vorbisPicture(picture).Data)
	for end := range len(picture) {
		require.Nil(t, vorbisPicture(picture[:end]))
	}
}

func TestMP4TextRequiresTextData(t *testing.T) {
	field := func(name string, kind uint32) []byte {
		b := binary.BigEndian.AppendUint32(nil, kind)
		b = append(b, 0, 0, 0, 0)
		return testMP4Box(name, testMP4Box("data", append(b, "Book"...)))
	}
	items := append(field("\xa9nam", 1), field("\xa9alb", 21)...)
	payload := testMP4Box("meta", append(make([]byte, 4), testMP4Box("ilst", items)...))
	res, size := bytesResource(payload)
	tags := mp4Tags(mp4Box{ctx: t.Context(), res: res, end: size})
	require.NotNil(t, tags)
	assert.Equal(t, "Book", tags.Title)
	assert.Empty(t, tags.Album)
}

func TestWebMDurationRemainsJSONSerializable(t *testing.T) {
	// Keep the duration in a streaming segment, with its encoded end outside
	// the small probe window.
	b := []byte{0x1a, 0x45, 0xdf, 0xa3, 0x80, 0x18, 0x53, 0x80, 0x67, 0x01, 0, 0, 0, 0x80, 0, 0, 0, 0x44, 0x89, 0x88}
	for _, value := range []float64{1000, math.Inf(1), math.NaN()} {
		res, size := bytesResource(binary.BigEndian.AppendUint64(slices.Clone(b), math.Float64bits(value)))
		result := probeAudioFile(t.Context(), res, size, audioLink("book.webm"), nil, false, 1)
		if value == 1000 {
			assert.Equal(t, 1.0, result.Duration)
		} else {
			assert.Zero(t, result.Duration)
		}
		_, err := json.Marshal(result)
		assert.NoError(t, err)
	}
}

type probeTestFetcher struct {
	links manifest.LinkList
	get   func(context.Context, manifest.Link) fetcher.Resource
}

func (f probeTestFetcher) Get(ctx context.Context, l manifest.Link) fetcher.Resource {
	return f.get(ctx, l)
}
func (f probeTestFetcher) Links(context.Context) (manifest.LinkList, error) { return f.links, nil }
func (f probeTestFetcher) Close()                                           {}

func TestAcceptanceHandlesOptionalMediaType(t *testing.T) {
	a := asset.FileWithMediaType(url.MustURLFromString("book.zip"), &mediatype.ZIP)
	f := probeTestFetcher{links: manifest.LinkList{audioLink("README"), audioLink("book.mp3")}}
	for _, p := range []AudioParser{NewParser(), NewRichParser()} {
		b, err := p.Parse(t.Context(), a, f)
		assert.NoError(t, err)
		assert.Nil(t, b)
	}
	b, err := imageparser.NewParser().Parse(t.Context(), a, f)
	assert.NoError(t, err)
	assert.Nil(t, b)
}

type contextResource struct {
	fetcher.Resource
	read   func(context.Context)
	closed bool
}

func (r *contextResource) Read(ctx context.Context, start, end int64) ([]byte, *fetcher.ResourceError) {
	r.read(ctx)
	return r.Resource.Read(ctx, start, end)
}
func (r *contextResource) Close() { r.closed = true }

func TestProbeUsesCallerContextAndStopsScheduling(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	base, _ := bytesResource([]byte(strings.Repeat("audio", 50)))
	var got context.Context
	res := &contextResource{Resource: base, read: func(c context.Context) { got = c; cancel() }}
	calls := 0
	f := probeTestFetcher{links: manifest.LinkList{audioLink("1.mp3"), audioLink("2.mp3")}, get: func(context.Context, manifest.Link) fetcher.Resource { calls++; return res }}
	a := asset.FileWithMediaType(url.MustURLFromString("book.zab"), &mediatype.ZAB)
	b, err := NewRichParser(WithConcurrency(1)).Parse(ctx, a, f)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, b)
	assert.Equal(t, ctx, got)
	assert.Equal(t, 1, calls)
	assert.True(t, res.closed)
}

func TestEnrichmentBudgetsApplyInReadingOrder(t *testing.T) {
	data := make([]byte, 128)
	copy(data, "TAGTrack")
	links := manifest.LinkList{audioLink("1.mp3"), audioLink("2.mp3"), audioLink("3.mp3")}
	for _, n := range []int{1, 3} {
		m := manifest.Manifest{ReadingOrder: slices.Clone(links)}
		f := probeTestFetcher{links: links, get: func(context.Context, manifest.Link) fetcher.Resource {
			r, _ := bytesResource(data)
			return r
		}}
		p := NewRichParser(WithConcurrency(n), WithRetainedCache())
		_, caches := p.enrich(t.Context(), f, links, &m, 512, len("Track"))
		assert.Equal(t, "Track", m.ReadingOrder[0].Title)
		assert.Empty(t, m.ReadingOrder[1].Title)
		assert.Empty(t, m.ReadingOrder[2].Title)
		require.Len(t, caches, 1)
		assert.Contains(t, caches, "1.mp3")
	}
}

func TestChapterCountsMatchBeforeExpansion(t *testing.T) {
	assert.Nil(t, chapterSampleSizes(mp4.Stsz{SampleSize: 2, SampleCount: maxChapters + 1}))
	assert.Nil(t, chapterSampleSizes(mp4.Stsz{SampleSize: maxChapterBytes, SampleCount: 2}))
	assert.Nil(t, chapterSampleSizes(mp4.Stsz{SampleCount: 3, EntrySize: []uint32{2, 2}}))
	assert.Equal(t, []uint32{5, 5}, chapterSampleSizes(mp4.Stsz{SampleSize: 5, SampleCount: 2}))
	deltas := []mp4.SttsEntry{{SampleCount: 2, SampleDelta: 100}, {SampleCount: 1, SampleDelta: 50}}
	assert.Equal(t, []float64{0, 1, 2}, chapterStarts(deltas, 3, 100))
	assert.Nil(t, chapterStarts(deltas, 2, 100))
	assert.Nil(t, chapterStarts(deltas, 4, 100))
}

func TestID3TitlesAcrossVersions(t *testing.T) {
	for _, version := range []byte{2, 3, 4} {
		text := []byte{3, 'B', 'o', 'o', 'k'}
		var frame []byte
		switch version {
		case 2:
			frame = []byte{'T', 'T', '2', 0, 0, byte(len(text))}
		case 3:
			frame = []byte{'T', 'I', 'T', '2', 0, 0, 0, byte(len(text) + 1), 0, 0x20, 1}
		case 4:
			frame = []byte{'T', 'I', 'T', '2', 0, 0, 0, byte(len(text) + 4), 0, 1, 0, 0, 0, byte(len(text))}
		}
		frame = append(frame, text...)
		header := []byte{'I', 'D', '3', version, 0, 0, 0, 0, 0, byte(len(frame))}
		res, size := bytesResource(append(header, frame...))
		tags := readAudioTags(t.Context(), res, size)
		require.NotNil(t, tags)
		assert.Equal(t, "Book", tags.Title)
	}
}

func TestOggCommentsCrossPageBoundaries(t *testing.T) {
	page := func(flags, seq byte, segments, data []byte) []byte {
		h := make([]byte, 27)
		copy(h, "OggS")
		h[5], h[14], h[18], h[26] = flags, 1, seq, byte(len(segments))
		binary.LittleEndian.PutUint32(h[22:], oggChecksum(h, segments, data))
		return append(append(h, segments...), data...)
	}
	le := binary.LittleEndian
	comment := append([]byte("OpusTags"), le.AppendUint32(nil, 240)...)
	comment = append(comment, bytes.Repeat([]byte("v"), 240)...)
	comment = le.AppendUint32(comment, 1)
	comment = le.AppendUint32(comment, uint32(len("TITLE=Opening")))
	comment = append(comment, "TITLE=Opening"...)
	stream := page(2, 0, []byte{255}, comment[:255])
	stream = append(stream, page(1, 1, []byte{byte(len(comment) - 255)}, comment[255:])...)
	r, size := bytesResource(stream)
	tags := readAudioTags(t.Context(), r, size)
	require.NotNil(t, tags)
	assert.Equal(t, "Opening", tags.Title)
}

func TestFLACReadsTagsWithUnknownLength(t *testing.T) {
	le := binary.LittleEndian
	b := le.AppendUint32(nil, 0)
	b = le.AppendUint32(b, 1)
	b = le.AppendUint32(b, uint32(len("TITLE=Opening")))
	b = append(b, "TITLE=Opening"...)
	raw := append([]byte{'f', 'L', 'a', 'C', 0x84, 0, 0, byte(len(b))}, b...)
	res, _ := bytesResource(raw)
	c := newReadCache(res, -1, 0, false)
	tags := readAudioTags(t.Context(), c, -1)
	require.NotNil(t, tags)
	assert.Equal(t, "Opening", tags.Title)
}

func TestRetainedCacheDoesNotStarveScatteredChapters(t *testing.T) {
	const (
		blockSize = 1 << 20
		chapters  = 40 // 40 * 1 MiB > 32 MiB maxProbeBytes
	)
	data := make([]byte, chapters*blockSize)
	offsets := make([]uint64, chapters)
	sizes := make([]uint32, chapters)
	want := make([]string, chapters)
	for i := range chapters {
		label := strings.Repeat("A", 1) + string(rune('0'+i/10)) + string(rune('0'+i%10))
		off := i*blockSize + 16
		binary.BigEndian.PutUint16(data[off:], uint16(len(label)))
		copy(data[off+2:], label)
		offsets[i] = uint64(off)
		sizes[i] = uint32(2 + len(label))
		want[i] = label
	}
	src := &servedResource{data: data}
	cache := newReadCache(src, int64(len(data)), blockSize, true)
	got := readChapterTitles(t.Context(), cache, offsets, sizes, 8)
	assert.Equal(t, want, got)
	assert.LessOrEqual(t, cache.fetched.Load(), int64(maxProbeBytes))
	snap := cache.snapshot()
	require.NotNil(t, snap)
	// Earlier chapters get full cached blocks until extraAvail runs out; later
	// chapters fall back to exact reads rather than failing.
	_, hitFirst := snap.slice(int64(offsets[0]), int64(offsets[0])+4)
	_, hitLast := snap.slice(int64(offsets[chapters-1]), int64(offsets[chapters-1])+4)
	assert.True(t, hitFirst)
	assert.False(t, hitLast)
}

func TestCachedResourceStreamPastEOF(t *testing.T) {
	data := []byte("01234567")
	probe := newReadCache(&servedResource{data: data}, int64(len(data)), 4, true)
	_, rerr := probe.Read(t.Context(), 0, 3)
	require.Nil(t, rerr)
	serveSrc := &servedResource{data: data}
	res := &cachedResource{Resource: serveSrc, cache: probe.snapshot()}

	var buf bytes.Buffer
	n, rerr := res.Stream(t.Context(), &buf, int64(len(data)), int64(len(data))+16)
	require.Nil(t, rerr)
	assert.Zero(t, n)
	assert.Empty(t, buf.Bytes())
	reads, streams, _ := serveSrc.counts()
	assert.Zero(t, reads)
	assert.Zero(t, streams)
}

func TestOggTagScanStopsAfterHeaderPackets(t *testing.T) {
	page := func(flags, seq byte, payload []byte) []byte {
		segments := []byte{byte(len(payload))}
		h := make([]byte, 27)
		copy(h, "OggS")
		h[5], h[14], h[18], h[26] = flags, 1, seq, 1
		binary.LittleEndian.PutUint32(h[22:], oggChecksum(h, segments, payload))
		return append(append(h, segments...), payload...)
	}
	spoof := append([]byte("OpusTags"), binary.LittleEndian.AppendUint32(nil, 0)...)
	spoof = binary.LittleEndian.AppendUint32(spoof, 1)
	spoof = binary.LittleEndian.AppendUint32(spoof, uint32(len("TITLE=Spoof")))
	spoof = append(spoof, "TITLE=Spoof"...)

	for _, ident := range [][]byte{[]byte("\x7fFLAC"), []byte("OpusHead01234567890")} {
		var stream []byte
		stream = append(stream, page(2, 0, ident)...)
		stream = append(stream, page(0, 1, []byte("audio-frame-1"))...)
		page2Offset := len(stream)
		stream = append(stream, page(0, 2, spoof)...)

		var maxEnd int64
		base, size := bytesResource(stream)
		tracked := &trackingResource{Resource: base, onRead: func(_, end int64) {
			if end > maxEnd {
				maxEnd = end
			}
		}}
		assert.Nil(t, readAudioTags(t.Context(), tracked, size))
		assert.Less(t, maxEnd, int64(page2Offset), "should stop before scanning later audio pages")
	}
}

type trackingResource struct {
	fetcher.Resource
	onRead func(start, end int64)
}

func (r *trackingResource) Read(ctx context.Context, start, end int64) ([]byte, *fetcher.ResourceError) {
	r.onRead(start, end)
	return r.Resource.Read(ctx, start, end)
}
