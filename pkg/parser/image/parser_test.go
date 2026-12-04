package image

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func futuristicTalesPath(t *testing.T) string {
	t.Helper()
	const lfsFixture = "./testdata/image/futuristic_tales.cbz"
	if fi, err := os.Stat(lfsFixture); err == nil && fi.Size() > 512 {
		return lfsFixture
	}
	var jpg bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 3)), nil))
	cbz := filepath.Join(t.TempDir(), "futuristic_tales.cbz")
	out, err := os.Create(cbz)
	require.NoError(t, err)
	zw := zip.NewWriter(out)
	root := "Cory Doctorow's Futuristic Tales of the Here and Now/"
	for _, name := range []string{"x-004.jpg", "a-fc.jpg", "ComicInfo.xml", "x-003.jpg", "x-002.jpg"} {
		w, err := zw.Create(root + name)
		require.NoError(t, err)
		data := jpg.Bytes()
		if name == "ComicInfo.xml" {
			data = []byte("<ComicInfo/>")
		}
		_, err = w.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, out.Close())
	return cbz
}

func withImageParser(t *testing.T, path string, f func(*pub.Builder)) {
	if path == "./testdata/image/futuristic_tales.cbz" {
		path = futuristicTalesPath(t)
	}
	u, _ := url.FromFilepath(path)
	a := asset.File(u)
	fet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
		ArchiveFactory: archive.NewArchiveFactory(),
	}, "")
	require.NoError(t, err)
	t.Cleanup(fet.Close)
	p, err := ImageParser{}.Parse(t.Context(), a, fet)
	require.NoError(t, err)
	f(p)
}

func TestImageCBZAccepted(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.cbz", func(p *pub.Builder) {
		assert.NotNil(t, p)
	})
}

func TestImageJPGAccepted(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.jpg", func(p *pub.Builder) {
		assert.NotNil(t, p)
	})
}

func TestImageConformsTo(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.cbz", func(p *pub.Builder) {
		require.NotNil(t, p)
		pub := p.Build()
		require.NotNil(t, pub)

		assert.Equal(t, pub.Manifest.Metadata.ConformsTo, manifest.Profiles{manifest.ProfileDivina})
	})
}

func TestImageReadingOrderAlphabetical(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.cbz", func(p *pub.Builder) {
		require.NotNil(t, p)
		pub := p.Build()
		require.NotNil(t, pub)
		base, _ := url.URLFromDecodedPath("Cory Doctorow's Futuristic Tales of the Here and Now/")

		hrefs := make([]string, 0, len(pub.Manifest.ReadingOrder))
		for _, roi := range pub.Manifest.ReadingOrder {
			hrefs = append(hrefs, base.Relativize(roi.URL(nil, nil)).String())
		}
		assert.Exactly(t, []string{
			"a-fc.jpg", "x-002.jpg", "x-003.jpg", "x-004.jpg",
		}, hrefs, "readingOrder should be sorted alphabetically")
	})
}

func TestImageCoverFirstItem(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.cbz", func(p *pub.Builder) {
		require.NotNil(t, p)
		pub := p.Build()
		require.NotNil(t, pub)

		coverItem := pub.Manifest.ReadingOrder.FirstWithRel("cover")
		require.NotNil(t, coverItem, "readingOrder should have an item with rel=cover")

		u, _ := url.URLFromDecodedPath("Cory Doctorow's Futuristic Tales of the Here and Now/a-fc.jpg")
		assert.Equal(t, manifest.NewHREF(u).String(), coverItem.Href.String())
	})
}

func TestImageTitleBasedOnRoot(t *testing.T) {
	withImageParser(t, "./testdata/image/futuristic_tales.cbz", func(p *pub.Builder) {
		require.NotNil(t, p)
		pub := p.Build()
		require.NotNil(t, pub)

		assert.Equal(
			t,
			"Cory Doctorow's Futuristic Tales of the Here and Now",
			pub.Manifest.Metadata.Title(),
			"publication title should be based on archive's root directory",
		)
	})
}

type countingLinksFetcher struct {
	fetcher.Fetcher
	calls int
}

func (f *countingLinksFetcher) Links(ctx context.Context) (manifest.LinkList, error) {
	f.calls++
	return f.Fetcher.Links(ctx)
}

func TestImageParserFixes(t *testing.T) {
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	psdHeader := append([]byte("8BPS\x00\x01"), make([]byte, 20)...)

	cbzPath := filepath.Join(t.TempDir(), "comic.cbz")
	out, err := os.Create(cbzPath)
	require.NoError(t, err)
	zw := zip.NewWriter(out)
	entries := []struct {
		name string
		data []byte
	}{
		{"Book/10.png", pngBuf.Bytes()},
		{"Book/2.psd", psdHeader},
		{"Book/1.png", pngBuf.Bytes()},
		{"Book/__MACOSX/Book/._1.png", pngBuf.Bytes()},
		{"Book/.thumbnails/1.png", pngBuf.Bytes()},
		{"Book/README", []byte("notes")},
	}
	for _, e := range entries {
		w, err := zw.Create(e.name)
		require.NoError(t, err)
		_, err = w.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, out.Close())

	u, err := url.FromFilepath(cbzPath)
	require.NoError(t, err)
	a := asset.File(u)
	rawFet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
		ArchiveFactory: archive.NewArchiveFactory(),
	}, "")
	require.NoError(t, err)
	defer rawFet.Close()

	cf := &countingLinksFetcher{Fetcher: rawFet}
	b, err := NewParser().Parse(t.Context(), a, cf)
	require.NoError(t, err)
	require.NotNil(t, b)
	assert.Equal(t, 1, cf.calls, "ImageParser should list fetcher once")

	var paths []string
	for _, l := range b.Manifest.ReadingOrder {
		paths = append(paths, l.URL(nil, nil).Path())
	}
	assert.Equal(t, []string{"Book/1.png", "Book/2.psd", "Book/10.png"}, paths)

	// Empty CBZ returns ErrNoBitmap
	emptyCBZ := filepath.Join(t.TempDir(), "empty.cbz")
	eout, err := os.Create(emptyCBZ)
	require.NoError(t, err)
	ezw := zip.NewWriter(eout)
	ew, err := ezw.Create("ComicInfo.xml")
	require.NoError(t, err)
	_, err = ew.Write([]byte("<ComicInfo/>"))
	require.NoError(t, err)
	require.NoError(t, ezw.Close())
	require.NoError(t, eout.Close())

	eu, err := url.FromFilepath(emptyCBZ)
	require.NoError(t, err)
	ea := asset.FileWithMediaType(eu, &mediatype.CBZ)
	efet, err := ea.CreateFetcher(t.Context(), asset.Dependencies{
		ArchiveFactory: archive.NewArchiveFactory(),
	}, "")
	require.NoError(t, err)
	defer efet.Close()

	_, err = NewParser().Parse(t.Context(), ea, efet)
	require.ErrorIs(t, err, ErrNoBitmap)
}
