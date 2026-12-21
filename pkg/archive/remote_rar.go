package archive

import (
	"bytes"
	"context"
	"io"
	"math"
	"sync"
	"time"

	"github.com/pkg/errors"
)

const remoteRARReadAhead = 64 << 10 // 64 KiB read-ahead window for header scanning and small reads

type rarCachedRange struct {
	offset int64
	data   []byte
}

// remoteRARAdapter adapts a RemoteArchiveReader into an io.ReaderAt with
// read-ahead buffering during open (so rardecode.List and scanRARHeaders share
// cached header windows without duplicate network requests) and a bounded
// range cache for entry reads.
type remoteRARAdapter struct {
	rdr         RemoteArchiveReader
	ready       bool
	openContext context.Context
	timeout     time.Duration

	cacheSizeThreshold  int64
	cacheCountThreshold int64

	// Opening windows are only mutated sequentially during openRemoteRAR
	// before makeReady clears them.
	opening []rarCachedRange

	cacheMutex   sync.RWMutex
	cachedRanges []rarCachedRange
}

func newRemoteRARAdapter(rdr RemoteArchiveReader, config RemoteArchiveConfig, head []byte) *remoteRARAdapter {
	config = normalizeRemoteConfig(config)
	a := &remoteRARAdapter{
		rdr:                 rdr,
		timeout:             config.Timeout,
		cacheSizeThreshold:  config.CacheSizeThreshold,
		cacheCountThreshold: config.CacheCountThreshold,
	}
	if len(head) > 0 {
		a.opening = append(a.opening, rarCachedRange{offset: 0, data: head})
	}
	return a
}

func normalizeRemoteConfig(config RemoteArchiveConfig) RemoteArchiveConfig {
	if config.Empty() {
		config = NewDefaultRemoteArchiveConfig()
	}
	if config.Timeout <= 0 {
		config.Timeout = NewDefaultRemoteArchiveConfig().Timeout
	}
	return config
}

func (r *remoteRARAdapter) context() context.Context {
	if !r.ready && r.openContext != nil {
		return r.openContext
	}
	return context.Background()
}

func (r *remoteRARAdapter) readOpening(p []byte, off int64) (int, bool) {
	var total int
	for len(p) > 0 {
		var matched bool
		for _, rng := range r.opening {
			if off >= rng.offset && off < rng.offset+int64(len(rng.data)) {
				n := copy(p, rng.data[off-rng.offset:])
				p = p[n:]
				off += int64(n)
				total += n
				matched = true
				break
			}
		}
		if !matched {
			return 0, false
		}
	}
	return total, true
}

func (r *remoteRARAdapter) fetchRange(ctx context.Context, off, length int64) ([]byte, error) {
	rc, err := r.rdr.ReadRange(ctx, off, length)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	buf := make([]byte, length)
	if _, err := io.ReadFull(rc, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// ReadAt implements io.ReaderAt.
func (r *remoteRARAdapter) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("read negative offset")
	}
	if len(p) == 0 {
		return 0, nil
	}

	length := r.rdr.Size()
	if off >= length {
		return 0, io.EOF
	}
	if int64(len(p)) > length-off {
		n, err := r.ReadAt(p[:length-off], off)
		if err == nil {
			err = io.EOF
		}
		return n, err
	}

	size := int64(len(p))

	if !r.ready {
		if n, ok := r.readOpening(p, off); ok {
			return n, nil
		}
		ctx, cancel := context.WithTimeout(r.context(), r.timeout)
		defer cancel()

		fetchLen := min(max(size, remoteRARReadAhead), length-off)
		buf, err := r.fetchRange(ctx, off, fetchLen)
		if err != nil {
			return 0, err
		}
		r.opening = append(r.opening, rarCachedRange{offset: off, data: buf})
		return copy(p, buf[:size]), nil
	}

	// Ready state: check bounded range cache first.
	r.cacheMutex.RLock()
	for _, rng := range r.cachedRanges {
		rngEnd := rng.offset + int64(len(rng.data))
		if off >= rng.offset && off+size <= rngEnd {
			n := copy(p, rng.data[off-rng.offset:off-rng.offset+size])
			r.cacheMutex.RUnlock()
			return n, nil
		}
	}
	r.cacheMutex.RUnlock()

	ctx, cancel := context.WithTimeout(r.context(), r.timeout)
	defer cancel()

	fetchLen := size
	if fetchLen < remoteRARReadAhead && r.cacheCountThreshold > 0 && r.cacheSizeThreshold >= remoteRARReadAhead {
		fetchLen = min(remoteRARReadAhead, length-off)
	}

	if fetchLen > r.cacheSizeThreshold || r.cacheCountThreshold <= 0 {
		// Too large to cache: stream directly into p without an extra copy.
		rc, err := r.rdr.ReadRange(ctx, off, size)
		if err != nil {
			return 0, err
		}
		defer func() { _ = rc.Close() }()
		return io.ReadFull(rc, p)
	}

	buf, err := r.fetchRange(ctx, off, fetchLen)
	if err != nil {
		return 0, err
	}

	r.cacheMutex.Lock()
	var exists bool
	for _, rng := range r.cachedRanges {
		if rng.offset == off && int64(len(rng.data)) == fetchLen {
			exists = true
			break
		}
	}
	if !exists {
		if int64(len(r.cachedRanges)) >= r.cacheCountThreshold {
			r.cachedRanges = r.cachedRanges[1:]
		}
		r.cachedRanges = append(r.cachedRanges, rarCachedRange{
			offset: off,
			data:   buf,
		})
	}
	r.cacheMutex.Unlock()

	return copy(p, buf[:size]), nil
}

func (r *remoteRARAdapter) makeReady() {
	r.ready = true
	r.openContext = nil
	// Retain the initial header window in the regular cache if it fits, so
	// subsequent non-solid opens reading the archive header at offset 0 don't
	// need a network round-trip.
	if len(r.opening) > 0 && r.cacheCountThreshold > 0 && int64(len(r.opening[0].data)) <= r.cacheSizeThreshold {
		r.cacheMutex.Lock()
		r.cachedRanges = append(r.cachedRanges, r.opening[0])
		r.cacheMutex.Unlock()
	}
	r.opening = nil
}

func (r *remoteRARAdapter) Close() error {
	r.cacheMutex.Lock()
	defer r.cacheMutex.Unlock()
	r.cachedRanges = nil
	r.opening = nil
	return nil
}

func openRemoteRAR(ctx context.Context, rdr *remoteRARAdapter, size int64, password string, options *RAROptions) (Archive, error) {
	rdr.openContext = ctx
	cfg := RARArchiveConfig{
		Password:      password,
		MinimizeReads: true,
	}
	if options != nil {
		cfg.RAROptions = *options
	}
	a, err := newRARArchive(rdr, size, rdr.Close, cfg)
	if err != nil {
		_ = rdr.Close()
		return nil, err
	}
	rdr.makeReady()
	return a, nil
}

// openRemoteArchive opens a remote ZIP or RAR archive without adding extra
// requests for ZIP archives.
func openRemoteArchive(ctx context.Context, rdr RemoteArchiveReader, config RemoteArchiveConfig, password string, zipOptions *ZIPOptions, rarOptions *RAROptions) (Archive, error) {
	config = normalizeRemoteConfig(config)
	size := rdr.Size()

	// Small archives are fetched in a single request and dispatched from memory.
	if size >= 0 && size <= min(config.CacheAllThreshold, int64(math.MaxInt)) {
		reqCtx, cancel := context.WithTimeout(ctx, config.Timeout)
		defer cancel()

		rc, err := rdr.ReadRange(reqCtx, 0, size)
		if err != nil {
			return nil, err
		}
		data := make([]byte, size)
		_, readErr := io.ReadFull(rc, data)
		closeErr := rc.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}

		if isRARSignature(data) {
			cfg := RARArchiveConfig{
				Password: password,
			}
			if rarOptions != nil {
				cfg.RAROptions = *rarOptions
			}
			return newRARArchive(bytes.NewReader(data), size, func() error { return nil }, cfg)
		}

		zipAdapter := newRemoteZIPAdapter(rdr, config)
		zipAdapter.completeBytes = data
		return openRemoteZIP(ctx, zipAdapter, size, password, zipOptions)
	}

	// Probe the tail for a ZIP central directory first so remote ZIPs incur
	// zero extra requests (including password-protected remote ZIPs).
	zipAdapter := newRemoteZIPAdapter(rdr, config)
	zipAdapter.openContext = ctx
	foundZIPDir, err := zipAdapter.prefetchDirectory()
	if err != nil {
		return nil, err
	}
	if !foundZIPDir && size >= int64(len(rarSig15)) {
		headLen := min(int64(remoteRARReadAhead), size)
		reqCtx, cancel := context.WithTimeout(ctx, config.Timeout)
		rarAdapter := newRemoteRARAdapter(rdr, config, nil)
		head, herr := rarAdapter.fetchRange(reqCtx, 0, headLen)
		cancel()
		if herr == nil && isRARSignature(head) {
			_ = zipAdapter.Close()
			rarAdapter.opening = append(rarAdapter.opening, rarCachedRange{offset: 0, data: head})
			return openRemoteRAR(ctx, rarAdapter, size, password, rarOptions)
		}
	}

	return finishOpenRemoteZIP(zipAdapter, size, password, zipOptions)
}
