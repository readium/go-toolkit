package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"iter"
	"math"
	"sort"
	"strings"
	"unicode/utf16"

	mp4 "github.com/abema/go-mp4"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"golang.org/x/sync/errgroup"
)

// chapterCoalesceGap is the largest gap between two chapter text samples that is
// still read in a single request. It keeps over-reading small while collapsing a
// chapter track stored contiguously into one read.
const chapterCoalesceGap = 64 << 10

// defaultChapterReadConcurrency bounds how many coalesced sample runs are
// fetched in parallel when the parser doesn't configure a concurrency. Chapter
// titles are often interleaved with the audio (one tiny sample every chapter),
// so a book can need dozens of scattered reads; fetching them concurrently
// hides the per-request latency of remote sources.
const defaultChapterReadConcurrency = 8

// mp4Box describes a validated half-open payload range. Each child must fit
// inside its parent. Only the fixed container paths used below are traversed.
type mp4Box struct {
	ctx        context.Context
	res        fetcher.Resource
	start, end int64
}

func (box mp4Box) children() iter.Seq2[string, mp4Box] {
	return func(yield func(string, mp4Box) bool) {
		for off := box.start; box.end-off >= 8; {
			header := readRange(box.ctx, box.res, off, min(int64(16), box.end-off))
			if len(header) < 8 {
				return
			}
			n := uint64(binary.BigEndian.Uint32(header))
			headerSize := int64(8)
			switch n {
			case 0:
				n = uint64(box.end - off)
			case 1:
				if len(header) < 16 {
					return
				}
				n = binary.BigEndian.Uint64(header[8:])
				headerSize = 16
			}
			if n < uint64(headerSize) || n > uint64(box.end-off) {
				return
			}
			end := off + int64(n)
			child := mp4Box{ctx: box.ctx, res: box.res, start: off + headerSize, end: end}
			if !yield(string(header[4:8]), child) {
				return
			}
			off = end
		}
	}
}

func (box mp4Box) child(name string) mp4Box {
	for typ, child := range box.children() {
		if typ == name {
			return child
		}
	}
	return mp4Box{}
}

func (box mp4Box) payload(limit int64) []byte {
	n := box.end - box.start
	if n <= 0 || n > limit {
		return nil
	}
	b := readRange(box.ctx, box.res, box.start, n)
	if int64(len(b)) != n {
		return nil
	}
	return b
}

func (box mp4Box) decode(dst mp4.IBox, limit int64) bool {
	b := box.child(dst.GetType().String()).payload(limit)
	if len(b) == 0 {
		return false
	}
	_, err := mp4.Unmarshal(bytes.NewReader(b), uint64(len(b)), dst, mp4.Context{})
	return err == nil
}

func probeMP4(ctx context.Context, res fetcher.Resource, size int64, extractChapters bool, concurrency int) (float64, []chapterEntry) {
	end := size
	if end < 0 {
		end = math.MaxInt64
	}
	root := mp4Box{ctx: ctx, res: res, end: end}
	moov := root.child("moov")
	var mvhd mp4.Mvhd
	var duration float64
	if moov.decode(&mvhd, 256) && mvhd.Timescale > 0 {
		duration = float64(mvhd.GetDuration()) / float64(mvhd.Timescale)
	}
	if !extractChapters {
		return duration, nil
	}
	// A Nero list holds up to 255 titles with one-byte lengths.
	if chapters := parseNeroChapters(moov.child("udta").child("chpl").payload(128 << 10)); len(chapters) > 0 {
		return duration, chapters
	}
	// Movie metadata has explicit box bounds. External sample offsets also
	// require the resource length before they can be validated.
	if size < 0 {
		return duration, nil
	}
	for typ, trak := range moov.children() {
		if typ != "trak" {
			continue
		}
		if chapters := chapterTrack(trak, size, concurrency); len(chapters) > 0 {
			return duration, chapters
		}
	}
	return duration, nil
}

const maxChapterBytes = 4 << 20 // total sample payload per track

func chapterTrack(trak mp4Box, fileSize int64, concurrency int) []chapterEntry {
	mdia := trak.child("mdia")
	var hdlr mp4.Hdlr
	var mdhd mp4.Mdhd
	if !mdia.decode(&hdlr, 4096) || string(hdlr.HandlerType[:]) != "text" || !mdia.decode(&mdhd, 128) || mdhd.Timescale == 0 {
		return nil
	}

	stbl := mdia.child("minf").child("stbl")
	var sz mp4.Stsz
	if !stbl.decode(&sz, 12+4*maxChapters) {
		return nil
	}
	sizes := chapterSampleSizes(sz)
	if len(sizes) == 0 {
		return nil
	}
	var stts mp4.Stts
	if !stbl.decode(&stts, 8+8*maxChapters) {
		return nil
	}
	starts := chapterStarts(stts.Entries, len(sizes), mdhd.Timescale)
	if len(starts) == 0 {
		return nil
	}

	var chunks []uint64
	var stco mp4.Stco
	if stbl.decode(&stco, 8+4*maxChapters) {
		for _, off := range stco.ChunkOffset {
			chunks = append(chunks, uint64(off))
		}
	} else {
		var co64 mp4.Co64
		if !stbl.decode(&co64, 8+8*maxChapters) {
			return nil
		}
		chunks = co64.ChunkOffset
	}
	var stsc mp4.Stsc
	if !stbl.decode(&stsc, 8+12*maxChapters) {
		return nil
	}
	offsets := sampleOffsets(sizes, chunks, stsc.Entries, uint64(fileSize))
	if len(offsets) != len(sizes) {
		return nil
	}
	titles := readChapterTitles(trak.ctx, trak.res, offsets, sizes, concurrency)
	var chapters []chapterEntry
	for i, title := range titles {
		if title != "" {
			chapters = append(chapters, chapterEntry{Title: title, Start: starts[i]})
		}
	}
	return chapters
}

func chapterSampleSizes(sz mp4.Stsz) []uint32 {
	if sz.SampleCount == 0 || sz.SampleCount > maxChapters {
		return nil
	}
	if sz.SampleSize == 0 {
		if len(sz.EntrySize) != int(sz.SampleCount) {
			return nil
		}
		return sz.EntrySize
	}
	if uint64(sz.SampleSize)*uint64(sz.SampleCount) > maxChapterBytes {
		return nil
	}
	sizes := make([]uint32, sz.SampleCount)
	for i := range sizes {
		sizes[i] = sz.SampleSize
	}
	return sizes
}

func chapterStarts(entries []mp4.SttsEntry, count int, timescale uint32) []float64 {
	if count <= 0 || count > maxChapters || timescale == 0 {
		return nil
	}
	starts := make([]float64, 0, count)
	var ticks uint64
	for _, e := range entries {
		if e.SampleCount > uint32(count-len(starts)) {
			return nil
		}
		for range e.SampleCount {
			starts = append(starts, float64(ticks)/float64(timescale))
			ticks += uint64(e.SampleDelta)
		}
	}
	if len(starts) != count {
		return nil
	}
	return starts
}

// sampleOffsets walks both tables once, checking every sample against the
// resource and the aggregate title budget before any title reads are issued.
func sampleOffsets(sizes []uint32, chunks []uint64, mapping []mp4.StscEntry, fileSize uint64) []uint64 {
	if len(mapping) == 0 || mapping[0].FirstChunk != 1 || len(sizes) > maxChapters {
		return nil
	}
	for i, e := range mapping {
		if uint64(e.FirstChunk) > uint64(len(chunks)) || e.SamplesPerChunk == 0 || (i > 0 && e.FirstChunk <= mapping[i-1].FirstChunk) {
			return nil
		}
	}
	offsets := make([]uint64, 0, len(sizes))
	total := uint64(0)
	group := 0
	for i, off := range chunks {
		if group+1 < len(mapping) && mapping[group+1].FirstChunk == uint32(i+1) {
			group++
		}
		n := mapping[group].SamplesPerChunk
		if uint64(n) > uint64(len(sizes)-len(offsets)) {
			return nil
		}
		for range n {
			size := uint64(sizes[len(offsets)])
			if size > maxChapterBytes-total || off > fileSize || size > fileSize-off {
				return nil
			}
			offsets = append(offsets, off)
			off += size
			total += size
		}
	}
	if len(offsets) != len(sizes) {
		return nil
	}
	return offsets
}

// readChapterTitles reads and decodes every chapter text sample, returning the
// titles indexed by sample.
//
// Chapter title samples are tiny (a few dozen bytes) but can be scattered across
// mdat. Reading each one through the block cache would pull a whole 256 KiB block
// per title, so instead this reuses already-cached blocks where possible and
// otherwise reads the exact sample bytes from the underlying resource, coalescing
// neighbouring samples into a single read.
func readChapterTitles(ctx context.Context, res fetcher.Resource, offsets []uint64, sizes []uint32, concurrency int) []string {
	titles := make([]string, len(offsets))
	if len(offsets) == 0 {
		return titles
	}
	if concurrency <= 0 {
		concurrency = defaultChapterReadConcurrency
	}

	// Underlying resource for exact reads, plus the cache (if any) to reuse.
	var cache *readCache
	read := res.Read
	if rc, ok := res.(*readCache); ok {
		cache = rc
		read = rc.readSource
	}

	// Process samples in offset order so neighbours can be coalesced.
	order := make([]int, 0, len(offsets))
	for i := range offsets {
		if sizes[i] >= 2 {
			order = append(order, i)
		}
	}
	sort.Slice(order, func(a, b int) bool { return offsets[order[a]] < offsets[order[b]] })

	// Coalesce neighbouring samples into runs of [lo, hi] covering order[i:j].
	type sampleRun struct {
		i, j   int
		lo, hi int64
	}
	var runs []sampleRun
	gapBudget := uint64(maxChapterBytes)
	for i := 0; i < len(order); {
		runStart := offsets[order[i]]
		runEnd := runStart + uint64(sizes[order[i]]) // exclusive
		j := i + 1
		for j < len(order) {
			off := offsets[order[j]]
			if off > runEnd {
				gap := off - runEnd
				if gap > chapterCoalesceGap || gap > gapBudget {
					break
				}
				gapBudget -= gap
			}
			if e := off + uint64(sizes[order[j]]); e > runEnd {
				runEnd = e
			}
			j++
		}
		runs = append(runs, sampleRun{i: i, j: j, lo: int64(runStart), hi: int64(runEnd) - 1})
		i = j
	}

	// Decide cache hits, exact-read admission, and optional block read-ahead in
	// run order before launching workers so the probe budget never makes the
	// extracted chapter list depend on goroutine scheduling, and speculative
	// block caching for WithRetainedCache cannot starve exact chapter reads.
	type plannedRun struct {
		sampleRun
		cached   []byte
		useCache bool
	}
	planned := make([]plannedRun, 0, len(runs))
	if cache == nil {
		for _, run := range runs {
			planned = append(planned, plannedRun{sampleRun: run})
		}
	} else {
		avail := max(int64(maxProbeBytes)-cache.fetched.Load(), 0)
		var exactTotal int64
		for _, run := range runs {
			if b, hit := cache.cachedSlice(run.lo, run.hi); hit {
				planned = append(planned, plannedRun{sampleRun: run, cached: b})
				continue
			}
			exact := max(run.hi, 1) - run.lo + 1
			if exact > avail-exactTotal {
				break
			}
			exactTotal += exact
			planned = append(planned, plannedRun{sampleRun: run})
		}
		if cache.retain && cache.size > 0 {
			extraAvail := avail - exactTotal
			blocksLeft := int64(maxCacheBlocks) - cache.blockCount.Load()
			for i := range planned {
				if planned[i].cached != nil {
					continue
				}
				lo := planned[i].lo
				hi := min(planned[i].hi, cache.size-1)
				if lo >= cache.size || hi < lo {
					continue
				}
				firstBlock := lo / cache.blockSize
				lastBlock := hi / cache.blockSize
				numBlocks := lastBlock - firstBlock + 1
				if numBlocks > blocksLeft {
					continue
				}
				off := firstBlock * cache.blockSize
				lastBase := lastBlock * cache.blockSize
				endOff := lastBase + min(cache.blockSize-1, cache.size-1-lastBase)
				blockBytes := max(endOff, 1) - off + 1
				exact := max(planned[i].hi, 1) - planned[i].lo + 1
				extra := max(blockBytes-exact, 0)
				if extra > extraAvail {
					continue
				}
				extraAvail -= extra
				blocksLeft -= numBlocks
				planned[i].useCache = true
			}
		}
	}

	// Fetch the runs concurrently: titles are often interleaved with the audio,
	// one run per chapter, and sequential round trips would dominate the open
	// time on remote sources. Each goroutine writes to distinct title indexes.
	var g errgroup.Group
	g.SetLimit(concurrency)
	for _, run := range planned {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			if ctx.Err() != nil {
				return nil
			}
			data := run.cached
			if data == nil && run.useCache {
				// The cache is being retained for serving the publication:
				// pull whole blocks through it (costing up to a block of
				// extra transfer per run) so the ranges a browser requests
				// around each chapter are later served from memory.
				if b, err := cache.Read(ctx, run.lo, run.hi); err == nil {
					data = b
				}
			}
			if data == nil {
				if b, err := read(ctx, run.lo, run.hi); err == nil {
					data = b
				}
			}

			for k := run.i; k < run.j; k++ {
				idx := order[k]
				start := int64(offsets[idx]) - run.lo
				end := start + int64(sizes[idx])
				if start >= 0 && end <= int64(len(data)) {
					titles[idx] = decodeChapterTitle(data[start:end])
				}
			}
			return nil
		})
	}
	_ = g.Wait()
	return titles
}

// decodeChapterTitle decodes a timed-text sample: a 16-bit big-endian length
// followed by the text payload, which may be UTF-8 or (with a BOM) UTF-16.
func decodeChapterTitle(sample []byte) string {
	if len(sample) < 2 {
		return ""
	}
	textLen := int(binary.BigEndian.Uint16(sample[:2]))
	if textLen <= 0 || 2+textLen > len(sample) {
		// Be lenient: fall back to whatever bytes follow the length prefix.
		textLen = len(sample) - 2
	}
	return decodeText(sample[2 : 2+textLen])
}

// parseNeroChapters parses a Nero `chpl` box payload: a FullBox header, an
// 8-bit chapter count (preceded by a 4-byte reserved field in version 1), then
// per chapter an 8-byte start time in 100 ns units and a length-prefixed UTF-8
// title.
func parseNeroChapters(b []byte) []chapterEntry {
	if len(b) < 5 {
		return nil
	}
	version := b[0]
	pos := 4 // version (1) + flags (3)
	if version != 0 {
		if len(b) < pos+5 {
			return nil
		}
		pos += 4 // reserved
	}
	count := int(b[pos])
	pos++

	chapters := make([]chapterEntry, 0, count)
	for range count {
		if pos+9 > len(b) {
			break
		}
		start := binary.BigEndian.Uint64(b[pos : pos+8])
		pos += 8
		titleLen := int(b[pos])
		pos++
		if pos+titleLen > len(b) {
			break
		}
		title := strings.TrimSpace(decodeText(b[pos : pos+titleLen]))
		pos += titleLen
		if title != "" {
			chapters = append(chapters, chapterEntry{Title: title, Start: float64(start) / 1e7})
		}
	}
	return chapters
}

// decodeText decodes a chapter title, honouring an optional UTF-16 byte-order
// mark and otherwise assuming UTF-8.
func decodeText(b []byte) string {
	if len(b) >= 2 {
		switch {
		case b[0] == 0xFE && b[1] == 0xFF:
			return decodeUTF16(b[2:], binary.BigEndian)
		case b[0] == 0xFF && b[1] == 0xFE:
			return decodeUTF16(b[2:], binary.LittleEndian)
		}
	}
	return string(b)
}

func decodeUTF16(b []byte, order binary.ByteOrder) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u16 := make([]uint16, len(b)/2)
	for i := range u16 {
		u16[i] = order.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u16))
}
