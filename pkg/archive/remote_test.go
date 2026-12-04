package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordedRead captures one ReadRange call and how many bytes were actually
// consumed from the reader it returned.
type recordedRead struct {
	offset   int64
	length   int64
	consumed int64
}

// countingRemoteReader is an in-memory RemoteArchiveReader that records every
// range request and the number of bytes read from it, so tests can assert how
// much a remote archive would really have transferred.
type countingRemoteReader struct {
	data  []byte
	reads []*recordedRead
}

func (r *countingRemoteReader) Size() int64 {
	return int64(len(r.data))
}

func (r *countingRemoteReader) ReadRange(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	rec := &recordedRead{offset: offset, length: length}
	r.reads = append(r.reads, rec)
	end := int64(len(r.data))
	if length >= 0 && offset+length < end {
		end = offset + length
	}
	if offset > end {
		offset = end
	}
	return &countingReadCloser{r: bytes.NewReader(r.data[offset:end]), rec: rec}, nil
}

func (r *countingRemoteReader) reset() {
	r.reads = nil
}

func (r *countingRemoteReader) totalConsumed() int64 {
	var total int64
	for _, rec := range r.reads {
		total += rec.consumed
	}
	return total
}

type countingReadCloser struct {
	r   *bytes.Reader
	rec *recordedRead
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.rec.consumed += int64(n)
	return n, err
}

func (c *countingReadCloser) Close() error {
	return nil
}

// buildRemoteTestZIP creates an in-memory ZIP with a small stored entry, a
// large stored entry (media-like), and a small deflated entry, returning the
// archive bytes and the content of the large entry.
func buildRemoteTestZIP(t *testing.T, bigSize int) (zipBytes []byte, big []byte) {
	t.Helper()
	big = make([]byte, bigSize)
	for i := range big {
		big[i] = byte((i * 7) % 251)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	small, err := zw.CreateHeader(&zip.FileHeader{Name: "small.bin", Method: zip.Store})
	require.NoError(t, err)
	smallData := bytes.Repeat([]byte("readium!"), 1280) // 10 KiB
	_, err = small.Write(smallData)
	require.NoError(t, err)

	bigW, err := zw.CreateHeader(&zip.FileHeader{Name: "big.bin", Method: zip.Store})
	require.NoError(t, err)
	_, err = bigW.Write(big)
	require.NoError(t, err)

	defl, err := zw.CreateHeader(&zip.FileHeader{Name: "small.txt", Method: zip.Deflate})
	require.NoError(t, err)
	_, err = defl.Write([]byte("hello deflated world"))
	require.NoError(t, err)

	require.NoError(t, zw.Close())
	return buf.Bytes(), big
}

// openCountingArchive opens the ZIP the same way the remote (HTTP/S3/GCS)
// archive factories do: through a remoteZIPAdapter with minimizeReads set.
func openCountingArchive(t *testing.T, zipBytes []byte) (*countingRemoteReader, Archive) {
	t.Helper()
	reader := &countingRemoteReader{data: zipBytes}
	rdr := newRemoteZIPAdapter(reader, RemoteArchiveConfig{
		Timeout:             time.Minute,
		CacheSizeThreshold:  1024 * 1024,
		CacheCountThreshold: 32,
		CacheAllThreshold:   1024, // Below the archive size, so nothing is fully cached
	})
	zr, err := zip.NewReader(rdr, int64(len(zipBytes)))
	require.NoError(t, err)
	rdr.makeReady()
	return reader, &gozipArchive{zip: zr, minimizeReads: true, closer: rdr.Close}
}

// A ranged Read of a stored entry must transfer roughly the requested range:
// no reading-and-discarding of the range's prefix, and no draining of the rest
// of the archive after the header probe.
func TestRemoteStoredEntryRangedReadBounded(t *testing.T) {
	zipBytes, big := buildRemoteTestZIP(t, 5<<20)
	reader, a := openCountingArchive(t, zipBytes)

	entry, err := a.Entry("big.bin")
	require.NoError(t, err)
	reader.reset()

	// 100 KiB read starting 4 MiB into the entry
	start := int64(4 << 20)
	length := int64(100 << 10)
	data, err := entry.Read(start, start+length-1)
	require.NoError(t, err)
	assert.Equal(t, big[start:start+length], data)

	// Header probe (30 bytes + bounded drain) plus the requested range;
	// before the fixes this consumed the 4 MiB prefix and the archive tail.
	consumed := reader.totalConsumed()
	assert.LessOrEqual(t, consumed, length+maxDrainBytes+1024,
		"ranged read should not transfer (much) more than the range itself, got %d bytes", consumed)
}

// plainWriter is a writer that deliberately does NOT implement io.ReaderFrom,
// mirroring how an http.ResponseWriter behind middleware may behave, so the
// copy loop's own read granularity is what is measured.
type plainWriter struct {
	buf bytes.Buffer
}

func (w *plainWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

// Streaming a range of a stored entry must fetch it in large chunks (one
// remote request per copy buffer) rather than one request per 32 KiB, and a
// second stream of the same entry must not re-fetch the entry header.
func TestRemoteStoredEntryStreamChunked(t *testing.T) {
	zipBytes, big := buildRemoteTestZIP(t, 5<<20)
	reader, a := openCountingArchive(t, zipBytes)

	entry, err := a.Entry("big.bin")
	require.NoError(t, err)
	reader.reset()

	// 3 MiB range: expect one 2 MiB chunk plus one 1 MiB chunk
	start := int64(1 << 20)
	length := int64(3 << 20)
	var buf plainWriter
	n, err := entry.Stream(&buf, start, start+length-1)
	require.NoError(t, err)
	assert.Equal(t, length, n)
	assert.Equal(t, big[start:start+length], buf.buf.Bytes())

	var bodyReads int
	for _, rec := range reader.reads {
		if rec.length >= 1<<20 {
			bodyReads++
		}
	}
	assert.Equal(t, 2, bodyReads, "3 MiB should stream as two large chunks, got reads: %+v", reader.reads)
	// Header probe + two chunks; a flood of small reads (e.g. one per 32 KiB)
	// would mean the copy buffer is being bypassed.
	assert.LessOrEqual(t, len(reader.reads), 3, "unexpected extra reads: %+v", reader.reads)
	assert.LessOrEqual(t, reader.totalConsumed(), length+maxDrainBytes+1024)

	// Second stream: the entry header is now cached (and chunks small enough
	// for the range cache may be too), so at most the body chunks are fetched
	// again — crucially, no extra header request.
	reader.reset()
	buf.buf.Reset()
	_, err = entry.Stream(&buf, start, start+length-1)
	require.NoError(t, err)
	assert.Equal(t, big[start:start+length], buf.buf.Bytes())
	assert.LessOrEqual(t, len(reader.reads), 2, "header should be cached after the first stream, got reads: %+v", reader.reads)
}

// Fully reading a small stored entry precaches it via a single open-ended
// request, which must not drain the remainder of the archive.
func TestRemoteSmallEntryReadDoesNotDrainArchive(t *testing.T) {
	zipBytes, _ := buildRemoteTestZIP(t, 5<<20)
	reader, a := openCountingArchive(t, zipBytes)

	entry, err := a.Entry("small.bin")
	require.NoError(t, err)
	reader.reset()

	data, err := entry.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, bytes.Repeat([]byte("readium!"), 1280), data)

	// Entry body is 10 KiB; the big entry follows it in the archive. Before
	// the drain fix this transferred the entire archive tail (> 5 MiB).
	consumed := reader.totalConsumed()
	assert.LessOrEqual(t, consumed, int64(10<<10)+maxDrainBytes+1024,
		"reading a small entry should not drain the archive tail, got %d bytes", consumed)
}

// Deflated entries are still read correctly through the adapter after the
// stored-entry changes.
func TestRemoteDeflatedEntryRead(t *testing.T) {
	zipBytes, _ := buildRemoteTestZIP(t, 2<<20)
	_, a := openCountingArchive(t, zipBytes)

	entry, err := a.Entry("small.txt")
	require.NoError(t, err)
	data, err := entry.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("hello deflated world"), data)

	// Ranged read of a deflated entry
	data, err = entry.Read(6, 13)
	require.NoError(t, err)
	assert.Equal(t, []byte("deflated"), data)
}

// shortReadRemoteReader is an in-memory RemoteArchiveReader whose readers
// return at most a few bytes per Read call, the way a network stream delivers
// data on TCP segment boundaries. Reads through the adapter must be immune to
// such short reads.
type shortReadRemoteReader struct {
	data  []byte
	chunk int
}

func (r *shortReadRemoteReader) Size() int64 {
	return int64(len(r.data))
}

func (r *shortReadRemoteReader) ReadRange(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	end := int64(len(r.data))
	if length >= 0 && offset+length < end {
		end = offset + length
	}
	if offset > end {
		offset = end
	}
	return &shortReadCloser{r: bytes.NewReader(r.data[offset:end]), chunk: r.chunk}, nil
}

type shortReadCloser struct {
	r     *bytes.Reader
	chunk int
}

func (c *shortReadCloser) Read(p []byte) (int, error) {
	if len(p) > c.chunk {
		p = p[:c.chunk]
	}
	return c.r.Read(p)
}

func (c *shortReadCloser) Close() error {
	return nil
}

// Local file headers are probed with a single 30-byte read of the remote
// stream. A stream returning fewer bytes per Read call must not result in a
// truncated header being parsed (wrong data offsets, "flate: corrupt input").
// Go's zip writer emits data-descriptor entries (zero sizes in the local
// header), matching the real-world EPUBs this was seen with.
func TestRemoteShortNetworkReads(t *testing.T) {
	zipBytes, big := buildRemoteTestZIP(t, 256<<10)
	reader := &shortReadRemoteReader{data: zipBytes, chunk: 7}
	rdr := newRemoteZIPAdapter(reader, RemoteArchiveConfig{
		Timeout:             time.Minute,
		CacheSizeThreshold:  1024 * 1024,
		CacheCountThreshold: 32,
		CacheAllThreshold:   1024, // Below the archive size, so nothing is fully cached
	})
	zr, err := zip.NewReader(rdr, int64(len(zipBytes)))
	require.NoError(t, err)
	rdr.makeReady()
	a := &gozipArchive{zip: zr, minimizeReads: true, closer: rdr.Close}

	entry, err := a.Entry("small.txt")
	require.NoError(t, err)
	data, err := entry.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("hello deflated world"), data)

	entry, err = a.Entry("big.bin")
	require.NoError(t, err)
	data, err = entry.Read(1000, 1999)
	require.NoError(t, err)
	assert.Equal(t, big[1000:2000], data)
}

func TestRemoteArchiveCacheOwnsItsBytes(t *testing.T) {
	source := &countingRemoteReader{data: []byte("0123456789")}
	for _, count := range []int64{0, 2} {
		r := newRemoteZIPAdapter(source, RemoteArchiveConfig{Timeout: time.Second, CacheCountThreshold: count, CacheSizeThreshold: 16})
		r.makeReady()
		buf := make([]byte, 4)
		_, err := r.ReadAt(buf, 2)
		require.NoError(t, err)
		clear(buf)
		_, err = r.ReadAt(buf, 2)
		require.NoError(t, err)
		assert.Equal(t, "2345", string(buf))
	}
}

func TestRemoteArchiveTailReads(t *testing.T) {
	source := &countingRemoteReader{data: bytes.Repeat([]byte("x"), 100_000)}
	r := newRemoteZIPAdapter(source, RemoteArchiveConfig{Timeout: time.Second})
	buf := make([]byte, 4)
	n, err := r.ReadAt(buf, 0)
	require.NoError(t, err)
	assert.Equal(t, len(buf), n)
	assert.Equal(t, int64(4), source.reads[0].length)
	n, err = r.ReadAt(buf, source.Size()-2)
	assert.ErrorIs(t, err, io.EOF)
	assert.Equal(t, 2, n)
}

func TestHTTPArchiveRangeMatchesObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 2-3/8")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("cd"))
	}))
	defer srv.Close()
	u, err := url.AbsoluteURLFromString(srv.URL)
	require.NoError(t, err)
	r := RemoteArchiveReaderFromHTTP(srv.Client(), u, 8)
	body, err := r.ReadRange(t.Context(), 2, 2)
	require.NoError(t, err)
	data, err := io.ReadAll(body)
	require.NoError(t, body.Close())
	require.NoError(t, err)
	assert.Equal(t, "cd", string(data))
	_, err = r.ReadRange(t.Context(), 1, 2)
	require.Error(t, err)
	_, err = RemoteArchiveReaderFromHTTP(srv.Client(), u, 12).ReadRange(t.Context(), 2, 2)
	require.Error(t, err)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newMemoryRangeClient(data []byte, totalClaim int64, onReq func(*http.Request) error) *http.Client {
	if totalClaim < 0 {
		totalClaim = int64(len(data))
	}
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if err := req.Context().Err(); err != nil {
				return nil, err
			}
			if onReq != nil {
				if err := onReq(req); err != nil {
					return nil, err
				}
			}
			h := make(http.Header)
			h.Set("Accept-Ranges", "bytes")
			if req.Method == http.MethodHead {
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        h,
					ContentLength: totalClaim,
					Body:          io.NopCloser(bytes.NewReader(nil)),
					Request:       req,
				}, nil
			}
			rng := strings.TrimPrefix(req.Header.Get("Range"), "bytes=")
			parts := strings.SplitN(rng, "-", 2)
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if end >= totalClaim {
				end = totalClaim - 1
			}
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalClaim))

			// Map virtual tail onto data when totalClaim > len(data)
			var slice []byte
			tailStart := totalClaim - int64(len(data))
			if start >= tailStart {
				relStart := start - tailStart
				relEnd := min(end-tailStart+1, int64(len(data)))
				if relStart < relEnd {
					slice = data[relStart:relEnd]
				}
			} else if end >= tailStart {
				zeros := make([]byte, tailStart-start)
				relEnd := min(end-tailStart+1, int64(len(data)))
				slice = append(zeros, data[:relEnd]...)
			} else {
				slice = make([]byte, min(end-start+1, 64<<10))
			}

			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				Header:        h,
				ContentLength: int64(len(slice)),
				Body:          io.NopCloser(bytes.NewReader(slice)),
				Request:       req,
			}, nil
		}),
	}
}

func TestRemoteArchiveDirectoryPrefetchAndGuards(t *testing.T) {
	// 1. Large central directory (>65 KiB) opens in 3 requests (HEAD + tail + directory) (#N8)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range 1200 {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:   fmt.Sprintf("chapter_%04d_with_a_fairly_long_entry_filename_padding.txt", i),
			Method: zip.Store,
		})
		require.NoError(t, err)
		_, _ = w.Write([]byte("ok"))
	}
	require.NoError(t, zw.Close())
	require.Greater(t, buf.Len(), 120<<10)

	var reqCount int
	client := newMemoryRangeClient(buf.Bytes(), -1, func(*http.Request) error {
		reqCount++
		return nil
	})
	u, err := url.AbsoluteURLFromString("http://example.test/large.zip")
	require.NoError(t, err)

	// Also verifies RemoteArchiveConfig with CacheCountThreshold set and Timeout == 0 (#N28)
	f := NewHTTPArchiveFactory(client, RemoteArchiveConfig{CacheCountThreshold: 8, CacheSizeThreshold: 1024})
	a, err := f.Open(t.Context(), u, "")
	require.NoError(t, err)
	assert.Len(t, a.Entries(), 1200)
	assert.LessOrEqual(t, reqCount, 3)
	a.Close()

	// 2. Forged ZIP64 claiming 2^32 entries on a 4 TiB virtual size is refused under 2 MiB (#16 remote)
	const virtualSize = int64(4) << 40
	var tail bytes.Buffer
	end64Off := uint64(virtualSize - directoryEndLen - directory64LocLen - directory64EndLen)
	var rec64 [directory64EndLen]byte
	binary.LittleEndian.PutUint32(rec64[0:], directory64EndSig)
	binary.LittleEndian.PutUint64(rec64[4:], directory64EndLen-12)
	binary.LittleEndian.PutUint64(rec64[24:], 1<<32) // records on disk
	binary.LittleEndian.PutUint64(rec64[32:], 1<<32) // total records
	binary.LittleEndian.PutUint64(rec64[40:], 0)     // dir size 0
	binary.LittleEndian.PutUint64(rec64[48:], end64Off)
	tail.Write(rec64[:])

	var loc64 [directory64LocLen]byte
	binary.LittleEndian.PutUint32(loc64[0:], directory64LocSig)
	binary.LittleEndian.PutUint64(loc64[8:], end64Off)
	binary.LittleEndian.PutUint32(loc64[16:], 1)
	tail.Write(loc64[:])

	var eocd [directoryEndLen]byte
	binary.LittleEndian.PutUint32(eocd[0:], directoryEndSig)
	binary.LittleEndian.PutUint16(eocd[8:], 0xffff)
	binary.LittleEndian.PutUint16(eocd[10:], 0xffff)
	binary.LittleEndian.PutUint32(eocd[12:], 0xffffffff)
	binary.LittleEndian.PutUint32(eocd[16:], 0xffffffff)
	tail.Write(eocd[:])

	badClient := newMemoryRangeClient(tail.Bytes(), virtualSize, nil)
	_, err = NewHTTPArchiveFactory(badClient, RemoteArchiveConfig{}).Open(t.Context(), u, "")
	assert.ErrorIs(t, err, zip.ErrFormat)

	// 3. Context cancellation during Open cancels immediately (#N27)
	ctx, cancel := context.WithCancel(t.Context())
	cancelClient := newMemoryRangeClient(buf.Bytes(), -1, func(r *http.Request) error {
		if r.Method == http.MethodGet {
			cancel()
			<-r.Context().Done()
			return r.Context().Err()
		}
		return nil
	})
	_, err = NewHTTPArchiveFactory(cancelClient, RemoteArchiveConfig{Timeout: time.Minute}).Open(ctx, u, "")
	assert.ErrorIs(t, err, context.Canceled)
}
