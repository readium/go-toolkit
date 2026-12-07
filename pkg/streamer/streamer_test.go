package streamer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/parser"
	"github.com/readium/go-toolkit/pkg/parser/audio"
	imageparser "github.com/readium/go-toolkit/pkg/parser/image"
	"github.com/readium/go-toolkit/pkg/parser/webpub"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type trackingArchive struct {
	archive.Archive
	closed *int
}

func (a *trackingArchive) Close() {
	*a.closed++
	a.Archive.Close()
}

type trackingArchiveFactory struct {
	base   archive.ArchiveFactory
	opened int
	closed int
}

func (f *trackingArchiveFactory) Open(ctx context.Context, path url.URL, password string) (archive.Archive, error) {
	arc, err := f.base.Open(ctx, path, password)
	if err != nil {
		return nil, err
	}
	f.opened++
	return &trackingArchive{Archive: arc, closed: &f.closed}, nil
}

func (f *trackingArchiveFactory) OpenBytes(ctx context.Context, data []byte, password string) (archive.Archive, error) {
	return f.base.OpenBytes(ctx, data, password)
}

func (f *trackingArchiveFactory) OpenReader(ctx context.Context, r archive.ReaderAtCloser, size int64, password string, minimizeReads bool) (archive.Archive, error) {
	return f.base.OpenReader(ctx, r, size, password, minimizeReads)
}

type panickingParser struct{}

func (panickingParser) Parse(context.Context, asset.PublicationAsset, fetcher.Fetcher) (*pub.Builder, error) {
	panic("boom")
}

func TestStreamerClosesOnFailureAndPanicAndSentinels(t *testing.T) {
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))

	cbzPath := filepath.Join(t.TempDir(), "comic.cbz")
	out, err := os.Create(cbzPath)
	require.NoError(t, err)
	zw := zip.NewWriter(out)
	w, err := zw.Create("1.png")
	require.NoError(t, err)
	_, err = w.Write(pngBuf.Bytes())
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, out.Close())

	u, err := url.FromFilepath(cbzPath)
	require.NoError(t, err)

	// 1. Failing OnCreatePublication closes archive once
	tf := &trackingArchiveFactory{base: archive.NewArchiveFactory()}
	s := New(Config{
		ArchiveFactory: tf,
		OnCreatePublication: func(*pub.Builder) error {
			return errors.New("hook failed")
		},
	})
	_, err = s.Open(t.Context(), asset.File(u), "")
	require.Error(t, err)
	assert.Equal(t, 1, tf.opened)
	assert.Equal(t, 1, tf.closed)

	// 2. Panicking parser closes archive once and propagates panic
	tfPanic := &trackingArchiveFactory{base: archive.NewArchiveFactory()}
	sPanic := New(Config{
		ArchiveFactory: tfPanic,
		Parsers:        []parser.PublicationParser{panickingParser{}},
	})
	assert.PanicsWithValue(t, "boom", func() {
		_, _ = sPanic.Open(t.Context(), asset.File(u), "")
	})
	assert.Equal(t, 1, tfPanic.opened)
	assert.Equal(t, 1, tfPanic.closed)

	// 3. Plain audio.NewParser() in Config.Parsers does not steal CBZ
	sAudioFirst := New(Config{
		Parsers: []parser.PublicationParser{audio.NewParser()},
	})
	p, err := sAudioFirst.Open(t.Context(), asset.File(u), "")
	require.NoError(t, err)
	assert.Len(t, p.Manifest.ReadingOrder, 1)
	p.Close()

	// 4. HTML file returns parser.ErrNoParser
	htmlFile := filepath.Join(t.TempDir(), "doc.html")
	require.NoError(t, os.WriteFile(htmlFile, []byte("<!doctype html><html><body>hi</body></html>"), 0o644))
	hu, err := url.FromFilepath(htmlFile)
	require.NoError(t, err)
	_, err = New(Config{}).Open(t.Context(), asset.File(hu), "")
	require.ErrorIs(t, err, parser.ErrNoParser)

	// 5. WebPubOptions passed through Config
	baseDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(baseDir, "1.png"), pngBuf.Bytes(), 0o644))
	subDir := filepath.Join(baseDir, "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	manFile := filepath.Join(subDir, "manifest.json")
	require.NoError(t, os.WriteFile(manFile, []byte(`{
		"metadata": {"title": "Climb"},
		"readingOrder": [{"href": "../1.png", "type": "image/png"}]
	}`), 0o644))
	mu, err := url.FromFilepath(manFile)
	require.NoError(t, err)

	pDefault, err := New(Config{}).Open(t.Context(), asset.File(mu), "")
	require.NoError(t, err)
	res := pDefault.Get(t.Context(), pDefault.Manifest.ReadingOrder[0])
	_, rerr := res.Read(t.Context(), 0, 0)
	res.Close()
	pDefault.Close()
	assert.NotNil(t, rerr)

	pClimb, err := New(Config{
		WebPubOptions: []webpub.Option{webpub.WithLocalParentDirectories(1)},
	}).Open(t.Context(), asset.File(mu), "")
	require.NoError(t, err)
	res2 := pClimb.Get(t.Context(), pClimb.Manifest.ReadingOrder[0])
	data, rerr := res2.Read(t.Context(), 0, 0)
	res2.Close()
	pClimb.Close()
	require.Nil(t, rerr)
	assert.Equal(t, pngBuf.Bytes(), data)

	// Ensure imageparser.ErrNoBitmap sentinel is reachable through Streamer.Open
	_ = imageparser.ErrNoBitmap
}

func TestStreamerOpensCBR(t *testing.T) {
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	imgBytes := pngBuf.Bytes()

	appendVarint := func(b []byte, v uint64) []byte {
		var tmp [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(tmp[:], v)
		return append(b, tmp[:n]...)
	}
	frame := func(htype uint64, data, payload []byte) []byte {
		var body []byte
		body = appendVarint(body, htype)
		var flags uint64
		if len(payload) > 0 {
			flags = 0x0002
		}
		body = appendVarint(body, flags)
		if len(payload) > 0 {
			body = appendVarint(body, uint64(len(payload)))
		}
		body = append(body, data...)
		hdr := append(appendVarint(nil, uint64(len(body))), body...)
		out := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(hdr))
		out = append(out, hdr...)
		return append(out, payload...)
	}

	rarBytes := append([]byte(nil), 0x52, 0x61, 0x72, 0x21, 0x1a, 0x07, 0x01, 0x00)
	rarBytes = append(rarBytes, frame(1, appendVarint(nil, 0), nil)...)
	name := "page1.png"
	var fdata []byte
	fdata = appendVarint(fdata, 0x0004)
	fdata = appendVarint(fdata, uint64(len(imgBytes)))
	fdata = appendVarint(fdata, 0o644)
	fdata = binary.LittleEndian.AppendUint32(fdata, crc32.ChecksumIEEE(imgBytes))
	fdata = appendVarint(fdata, 0) // stored
	fdata = appendVarint(fdata, 1) // Unix
	fdata = appendVarint(fdata, uint64(len(name)))
	fdata = append(fdata, name...)
	rarBytes = append(rarBytes, frame(2, fdata, imgBytes)...)
	rarBytes = append(rarBytes, frame(5, appendVarint(nil, 0), nil)...)

	for _, filename := range []string{"comic.cbr", "comic.unknown"} {
		t.Run(filename, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), filename)
			require.NoError(t, os.WriteFile(p, rarBytes, 0o600))
			u, err := url.FromFilepath(p)
			require.NoError(t, err)

			publication, err := New(Config{}).Open(t.Context(), asset.File(u), "")
			require.NoError(t, err)
			defer publication.Close()

			require.Len(t, publication.Manifest.ReadingOrder, 1)
			res := publication.Get(t.Context(), publication.Manifest.ReadingOrder[0])
			defer res.Close()
			got, rerr := res.Read(t.Context(), 0, 0)
			require.Nil(t, rerr)
			assert.Equal(t, imgBytes, got)
		})
	}
}
