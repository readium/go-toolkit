package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"hash/crc32"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var archives = []string{"./testdata/epub.epub", "./testdata/epub", "./testdata/epub.rar"}

var entryList = []string{
	"mimetype",
	"EPUB/cover.xhtml",
	"EPUB/css/epub.css",
	"EPUB/css/nav.css",
	"EPUB/images/cover.png",
	"EPUB/nav.xhtml",
	"EPUB/package.opf",
	"EPUB/s04.xhtml",
	"EPUB/toc.ncx",
	"META-INF/container.xml",
}

// Helper to make it easy to run the same test with different archives
func withArchives(t *testing.T, callback func(archive Archive)) {
	for _, archivePath := range archives {
		t.Log(archivePath)
		u, _ := url.FromFilepath(archivePath)
		archive, err := DefaultArchiveFactory{}.Open(t.Context(), u, "")
		assert.NoError(t, err)
		callback(archive)
	}
}

func TestArchiveOpens(t *testing.T) {
	withArchives(t, func(archive Archive) {
		// Do Nothing
	})
}

func TestArchiveEntryListCorrect(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entries := archive.Entries()
		for _, ele := range entryList {
			contains := false
			for _, entry := range entries {
				if entry.Path() == ele {
					contains = true
					break
				}
			}
			assert.True(t, contains, "archive should contain entry "+ele)
		}
	})
}

func TestArchiveMissingEntry(t *testing.T) {
	withArchives(t, func(archive Archive) {
		_, err := archive.Entry("unknown")
		assert.Error(t, err, "archive shouldn't contain an \"unknown\" entry")
	})
}

func TestArchiveFullReading(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entry, err := archive.Entry("mimetype")
		if assert.NoError(t, err) {
			b, err := entry.Read(0, 0)
			if assert.NoError(t, err) {
				assert.Equal(t, "application/epub+zip", string(b))
			}

			var tmp bytes.Buffer
			n, err := entry.Stream(&tmp, 0, 0)
			if assert.NoError(t, err) {
				assert.EqualValues(t, 20, n)
				assert.Equal(t, "application/epub+zip", tmp.String())
			}
		}
	})
}

func TestArchivePartialReading(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entry, err := archive.Entry("mimetype")
		if assert.NoError(t, err) {
			b, err := entry.Read(0, 10)
			if assert.NoError(t, err) {
				assert.Equal(t, "application", string(b))
				assert.Equal(t, 11, len(b))
			}

			var tmp bytes.Buffer
			n, err := entry.Stream(&tmp, 0, 10)
			if assert.NoError(t, err) {
				assert.EqualValues(t, 11, n)
				s := tmp.String()
				assert.Equal(t, "application", s)
				assert.Equal(t, 11, len(s))
			}
		}
	})
}

func TestArchiveOutOfRangeClamping(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entry, err := archive.Entry("mimetype")
		if assert.NoError(t, err) {
			b, err := entry.Read(-5, 60)
			if assert.NoError(t, err) {
				assert.Equal(t, "application/epub+zip", string(b))
				assert.Equal(t, 20, len(b))
			}

			var tmp bytes.Buffer
			n, err := entry.Stream(&tmp, -5, 60)
			if assert.NoError(t, err) {
				assert.EqualValues(t, 20, n)
				s := tmp.String()
				assert.Equal(t, "application/epub+zip", s)
				assert.Equal(t, 20, len(s))
			}
		}
	})
}

func TestArchiveDecreasingRange(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entry, err := archive.Entry("mimetype")
		if assert.NoError(t, err) {
			_, err = entry.Read(60, 20)
			assert.Error(t, err, "decreasing ranges are not satisfiable")

			var tmp bytes.Buffer
			_, err = entry.Stream(&tmp, 60, 20)
			assert.Error(t, err, "decreasing ranges are not satisfiable")
		}
	})
}

func TestArchiveEntrySize(t *testing.T) {
	withArchives(t, func(archive Archive) {
		entry, err := archive.Entry("mimetype")
		if assert.NoError(t, err) {
			assert.EqualValues(t, 20, entry.Length())
		}
	})
}

func TestZipEncryptedAndEmptyEntries(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Encrypted non-empty stored entry
	payload := []byte("secret-bytes-1234")
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "secret.bin",
		Method:             zip.Store,
		Flags:              zipFlagEncrypted,
		CRC32:              crc32.ChecksumIEEE(payload),
		CompressedSize64:   uint64(len(payload)),
		UncompressedSize64: uint64(len(payload)),
	})
	require.NoError(t, err)
	_, err = w.Write(payload)
	require.NoError(t, err)

	// Empty deflated entry flagged encrypted -> reads empty
	_, err = zw.CreateRaw(&zip.FileHeader{
		Name:   "empty.txt",
		Method: zip.Deflate,
		Flags:  zipFlagEncrypted,
	})
	require.NoError(t, err)

	// Deflated entry claiming content with 0 compressed bytes -> fails (#N2)
	_, err = zw.CreateRaw(&zip.FileHeader{
		Name:               "lying.txt",
		Method:             zip.Deflate,
		CompressedSize64:   0,
		UncompressedSize64: 100,
	})
	require.NoError(t, err)

	require.NoError(t, zw.Close())

	for _, minReads := range []bool{false, true} {
		a := openZip(t, buf.Bytes(), minReads)

		sec, err := a.Entry("secret.bin")
		require.NoError(t, err)
		_, err = sec.Read(0, 0)
		assert.ErrorIs(t, err, zip.ErrAlgorithm)
		_, err = sec.Stream(io.Discard, 0, 0)
		assert.ErrorIs(t, err, zip.ErrAlgorithm)

		emp, err := a.Entry("empty.txt")
		require.NoError(t, err)
		d, err := emp.Read(0, 0)
		require.NoError(t, err)
		assert.Empty(t, d)
		n, err := emp.Stream(io.Discard, 0, 0)
		require.NoError(t, err)
		assert.Zero(t, n)

		lying, err := a.Entry("lying.txt")
		require.NoError(t, err)
		_, err = lying.Read(0, 0)
		assert.Error(t, err)
		_, err = lying.Stream(io.Discard, 0, 0)
		assert.Error(t, err)
	}
}

func TestZipWholeVerificationAndZeroCRCTolerance(t *testing.T) {
	content := bytes.Repeat([]byte("verify-me!"), 200)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Bad CRC stored
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "bad_stored.bin",
		Method:             zip.Store,
		CRC32:              crc32.ChecksumIEEE(content) + 1,
		CompressedSize64:   uint64(len(content)),
		UncompressedSize64: uint64(len(content)),
	})
	require.NoError(t, err)
	_, err = w.Write(content)
	require.NoError(t, err)

	// Zero CRC without data descriptor -> tolerated like Go's archive/zip
	w, err = zw.CreateRaw(&zip.FileHeader{
		Name:               "zero_crc.bin",
		Method:             zip.Store,
		CRC32:              0,
		CompressedSize64:   uint64(len(content)),
		UncompressedSize64: uint64(len(content)),
	})
	require.NoError(t, err)
	_, err = w.Write(content)
	require.NoError(t, err)

	require.NoError(t, zw.Close())

	for _, minReads := range []bool{false, true} {
		a := openZip(t, buf.Bytes(), minReads)

		bad, err := a.Entry("bad_stored.bin")
		require.NoError(t, err)
		_, err = bad.Read(0, 0)
		assert.ErrorIs(t, err, zip.ErrChecksum)
		_, err = bad.Read(0, math.MaxInt64)
		assert.ErrorIs(t, err, zip.ErrChecksum)
		_, err = bad.Stream(io.Discard, 0, 0)
		assert.ErrorIs(t, err, zip.ErrChecksum)

		zero, err := a.Entry("zero_crc.bin")
		require.NoError(t, err)
		got, err := zero.Read(0, 0)
		require.NoError(t, err)
		assert.Equal(t, content, got)
	}
}

func TestZipRangedBoundsAndSmallStreamBuffers(t *testing.T) {
	// Huge declared size (> MaxInt64) on a tiny archive via NewGoZIPArchive
	payload := []byte("short")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "huge.bin",
		Method:             zip.Store,
		CRC32:              crc32.ChecksumIEEE(payload),
		CompressedSize64:   uint64(len(payload)),
		UncompressedSize64: 1 << 63,
	})
	require.NoError(t, err)
	_, err = w.Write(payload)
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	// Bypass checkSizes stored check by testing deflated huge claim too
	a := NewGoZIPArchive(zr, func() error { return nil }, false)
	e, err := a.Entry("huge.bin")
	require.NoError(t, err)
	_, err = e.Read(0, math.MaxInt64)
	assert.ErrorIs(t, err, zip.ErrFormat)

	// Deflated short entry: Stream skip past content returns -1 and ErrUnexpectedEOF (#N25)
	var cbuf bytes.Buffer
	fw, err := flate.NewWriter(&cbuf, flate.DefaultCompression)
	require.NoError(t, err)
	_, _ = fw.Write(bytes.Repeat([]byte("a"), 100))
	require.NoError(t, fw.Close())

	var zbuf bytes.Buffer
	zw2 := zip.NewWriter(&zbuf)
	w2, err := zw2.CreateRaw(&zip.FileHeader{
		Name:               "short_deflate.txt",
		Method:             zip.Deflate,
		CompressedSize64:   uint64(cbuf.Len()),
		UncompressedSize64: 5000,
	})
	require.NoError(t, err)
	_, _ = w2.Write(cbuf.Bytes())
	require.NoError(t, zw2.Close())

	a2 := openZip(t, zbuf.Bytes(), false)
	se, err := a2.Entry("short_deflate.txt")
	require.NoError(t, err)
	n, err := se.Stream(io.Discard, 1000, 1099)
	assert.Equal(t, int64(-1), n)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
	_, err = se.Read(10, 500)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)

	// 3 MiB stored entry streamed from memory allocates small buffer (<256 KiB, not 2 MiB) (#13c)
	bigZip := zipWith(t, "three_mb.bin", zip.Store, make([]byte, 3<<20))
	ba, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), bigZip, "")
	require.NoError(t, err)
	be, err := ba.Entry("three_mb.bin")
	require.NoError(t, err)
	assert.Less(t, allocated(func() {
		_, err := be.Stream(io.Discard, 0, 0)
		require.NoError(t, err)
	}), uint64(256<<10))
}

func TestZipNamesAndOptions(t *testing.T) {
	const customMethod = 93
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.RegisterCompressor(customMethod, func(w io.Writer) (io.WriteCloser, error) {
		return nopWriteCloser{w}, nil
	})

	// Directory entry with trailing slash
	_, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype/", Method: zip.Store})
	require.NoError(t, err)

	// Climbing name
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "/001.png", Method: zip.Store})
	require.NoError(t, err)
	_, _ = w.Write([]byte("page1"))

	// CP437 non-UTF8 name ("Café.txt" in CP437: C a f 0x82 . t x t)
	rawCP437 := "OEBPS/Caf\x82.xhtml"
	w, err = zw.CreateHeader(&zip.FileHeader{Name: rawCP437, NonUTF8: true, Method: zip.Store})
	require.NoError(t, err)
	_, _ = w.Write([]byte("<html/>"))

	// Custom compression method entry
	w, err = zw.CreateHeader(&zip.FileHeader{Name: "custom.dat", Method: customMethod})
	require.NoError(t, err)
	_, _ = w.Write([]byte("custom-payload"))

	require.NoError(t, zw.Close())

	factory := NewArchiveFactoryWithOptions(ZIPOptions{
		Decompressors: map[uint16]zip.Decompressor{
			customMethod: io.NopCloser,
		},
	})
	a, err := factory.OpenBytes(t.Context(), buf.Bytes(), "")
	require.NoError(t, err)
	defer a.Close()

	// Directory is neither listed nor found as file
	_, err = a.Entry("mimetype")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	// Climbing name is listed and found as "001.png"
	e1, err := a.Entry("001.png")
	require.NoError(t, err)
	d1, err := e1.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("page1"), d1)

	// CP437 name is decoded to UTF-8 AND found by raw archive spelling
	ec, err := a.Entry("OEBPS/Café.xhtml")
	require.NoError(t, err)
	ecRaw, err := a.Entry(rawCP437)
	require.NoError(t, err)
	assert.Same(t, ec, ecRaw)
	dc, err := ec.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("<html/>"), dc)

	// Custom decompressor works even with minimizeReads=true (#52 + #59)
	rcClient := newMemoryRangeClient(buf.Bytes(), -1, nil)
	httpFactory := NewHTTPArchiveFactoryWithOptions(rcClient, RemoteArchiveConfig{CacheAllThreshold: 1}, ZIPOptions{
		Decompressors: map[uint16]zip.Decompressor{
			customMethod: io.NopCloser,
		},
	})
	u, err := url.AbsoluteURLFromString("http://example.test/book.cbz")
	require.NoError(t, err)
	ra, err := httpFactory.Open(t.Context(), u, "")
	require.NoError(t, err)
	defer ra.Close()
	ce, err := ra.Entry("custom.dat")
	require.NoError(t, err)
	cd, err := ce.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("custom-payload"), cd)

	// Non-deflate compressed entries support raw compressed reads/streams,
	// while GZIP wrapping stays restricted to DEFLATE.
	rawComp, err := ce.ReadCompressed()
	require.NoError(t, err)
	assert.Equal(t, []byte("custom-payload"), rawComp)
	var streamBuf bytes.Buffer
	_, err = ce.StreamCompressed(&streamBuf)
	require.NoError(t, err)
	assert.Equal(t, []byte("custom-payload"), streamBuf.Bytes())
	_, err = ce.ReadCompressedGzip()
	assert.Error(t, err)
	_, err = ce.StreamCompressedGzip(io.Discard)
	assert.Error(t, err)
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestWalkEntriesAndExplodedResizing(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.txt")
	p2 := filepath.Join(dir, "b.txt")
	require.NoError(t, os.WriteFile(p1, bytes.Repeat([]byte("x"), 4096), 0o600))
	require.NoError(t, os.WriteFile(p2, []byte("0123456789"), 0o600))

	ea := NewExplodedArchive(dir)
	e1, err := ea.Entry("a.txt")
	require.NoError(t, err)
	e2, err := ea.Entry("b.txt")
	require.NoError(t, err)

	// Shrink a.txt and grow b.txt after entry lookup (#20)
	require.NoError(t, os.Truncate(p1, 10))
	require.NoError(t, os.WriteFile(p2, []byte("0123456789abcdefghij"), 0o600))

	d1, err := e1.Read(0, 0)
	require.NoError(t, err)
	assert.Len(t, d1, 10)
	d2, err := e2.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, "0123456789abcdefghij", string(d2))

	// WalkEntries stops early with fs.SkipAll and honors context cancellation
	walker := ea.(EntriesWalker)
	var seen int
	err = walker.WalkEntries(t.Context(), func(Entry) error {
		seen++
		return fs.SkipAll
	})
	require.NoError(t, err)
	assert.Equal(t, 1, seen)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = walker.WalkEntries(ctx, func(Entry) error { return nil })
	assert.ErrorIs(t, err, context.Canceled)
}
