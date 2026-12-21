package epub

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasComicMetadata(t *testing.T) {
	for _, tt := range []struct {
		name     string
		prefix   string
		metadata string
		want     bool
	}{
		{"book-type", "", `<meta name="book-type" content="comic"/>`, true},
		{"book-type with whitespace", "", `<meta name="book-type"				content=" comic " />`, true},
		{"book-type of another kind", "", `<meta name="book-type" content="children"/>`, false},
		{"publication-type", "", `<meta name="publication-type" content="comic"/>`, true},
		{"dc:type", "", `<dc:type>comic</dc:type>`, true},
		{"dc:type in capitals", "", `<dc:type>Comic</dc:type>`, true},
		{"one of the dc:types", "", `<dc:type>edupub</dc:type><dc:type>comic</dc:type>`, true},
		{"other dc:type", "", `<dc:type>dictionary</dc:type>`, false},
		{"omf:version", "omf: http://openmangaformat.org/schema/1.0", `<meta property="omf:version" >omf.1.0</meta>`, true},
		{"omf:version with an undeclared prefix", "", `<meta property="omf:version">omf.1.0</meta>`, true},
		{"fixed layout alone", "", `<meta property="rendition:layout">pre-paginated</meta><meta name="fixed-layout" content="true"/>`, false},
		{"nothing", "", ``, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opf := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id" prefix="%s">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">urn:uuid:1</dc:identifier><dc:title>T</dc:title><dc:language>en</dc:language>
%s
</metadata>
<manifest><item id="p" href="p.xhtml" media-type="application/xhtml+xml"/></manifest>
<spine><itemref idref="p"/></spine>
</package>`, tt.prefix, tt.metadata)
			pd, err := parsePackageDocumentData([]byte(opf), url.MustURLFromString("OEBPS/content.opf"))
			require.NoError(t, err)
			assert.Equal(t, tt.want, hasComicMetadata(metadataAdapter{
				epubVersion: pd.EPUBVersion,
				items:       pd.metadata.global,
				links:       pd.metadata.links,
			}))
		})
	}
}

// comicEPUB describes an exploded EPUB of a comic written by writeComicEPUB.
type comicEPUB struct {
	prefix   string            // Prefixes of the package
	metadata string            // Elements added to the <metadata>
	manifest string            // <item>s, besides those of the navigation document and its stylesheet
	spine    string            // <itemref>s
	files    map[string]string // Files of the package, relative to the package document
	images   map[string][2]int // Images of the package, relative to the package document, with their width and height
}

const comicNavDoc = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head><title>Contents</title><meta name="viewport" content="width=900, height=1350"/></head>
<body><nav epub:type="toc"><ol>
<li><a href="xhtml/p-001.xhtml">Cover</a></li>
<li><a href="xhtml/p-003.xhtml#chapter1">Chapter 1</a></li>
</ol></nav></body>
</html>`

// comicPageXHTML is a page displaying an image in an <svg>, relative to its folder.
func comicPageXHTML(img string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>Page</title><link rel="stylesheet" type="text/css" href="../style/fixed-layout.css"/><meta name="viewport" content="width=900, height=1350"/></head>
<body><div class="main"><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="100%" height="100%" viewBox="0 0 900 1350">
<image width="900" height="1350" xlink:href="` + img + `"/>
</svg></div></body>
</html>`
}

const comicBlankXHTML = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>Blank</title><link rel="stylesheet" type="text/css" href="../style/fixed-layout.css"/><meta name="viewport" content="width=900, height=1350"/></head>
<body><div class="page"></div></body>
</html>`

// writeComicEPUB writes the EPUB to a temporary directory, and returns a
// fetcher of its files.
func writeComicEPUB(t *testing.T, e comicEPUB) fetcher.Fetcher {
	t.Helper()
	dir := t.TempDir()
	write := func(path string, data []byte) {
		path = filepath.Join(dir, filepath.FromSlash(path))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, data, 0o644))
	}

	write("META-INF/container.xml", []byte(`<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`))
	write("OEBPS/content.opf", fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id" prefix="%s">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">urn:uuid:4e6fd2a3-0d2c-4b5e-9e0a-9a3d2b1c7f00</dc:identifier>
<dc:title>Comic</dc:title>
<dc:language>en</dc:language>
<meta property="dcterms:modified">2026-01-01T00:00:00Z</meta>
%s
</metadata>
<manifest>
<item id="nav" href="nav.xhtml" properties="nav" media-type="application/xhtml+xml"/>
<item id="css" href="style/fixed-layout.css" media-type="text/css"/>
%s
</manifest>
<spine page-progression-direction="rtl">
%s
</spine>
</package>`, e.prefix, e.metadata, e.manifest, e.spine))
	write("OEBPS/nav.xhtml", []byte(comicNavDoc))
	write("OEBPS/style/fixed-layout.css", []byte(`html, body { margin: 0; padding: 0; } .cover { background-image: url(../image/missing.jpg); }`))
	for path, content := range e.files {
		write("OEBPS/"+path, []byte(content))
	}
	for path, size := range e.images {
		var buf bytes.Buffer
		require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, size[0], size[1]))))
		write("OEBPS/"+path, buf.Bytes())
	}

	f := fetcher.NewFileFetcher("", dir)
	t.Cleanup(f.Close)
	return f
}

func parseComic(t *testing.T, e comicEPUB, level DivinaSniffingLevel) *pub.Publication {
	t.Helper()
	f := writeComicEPUB(t, e)
	builder, err := NewParser(WithDivinaSniffingLevel(level)).Parse(t.Context(), fakeEPUBAsset{name: "comic.epub"}, f)
	require.NoError(t, err)
	require.NotNil(t, builder)
	publication := builder.Build()
	t.Cleanup(publication.Close)
	return publication
}

func hrefs(ll manifest.LinkList) []string {
	ret := make([]string, len(ll))
	for i, l := range ll {
		ret[i] = l.Href.String()
	}
	return ret
}

func isDivina(m manifest.Manifest) bool {
	return m.ConformsTo(manifest.ProfileDivina) && !m.ConformsTo(manifest.ProfileEPUB)
}

// fallbackComic has pages with an image fallback, and nothing else telling
// it is a comic.
var fallbackComic = comicEPUB{
	metadata: `<meta property="rendition:layout">pre-paginated</meta>`,
	manifest: `
<item id="i1" href="image/i-001.png" media-type="image/png" properties="cover-image"/>
<item id="i2" href="image/i-002.png" media-type="image/png"/>
<item id="i3" href="image/i-003.png" media-type="image/png"/>
<item id="p1" href="xhtml/p-001.xhtml" media-type="application/xhtml+xml" properties="svg" fallback="i1"/>
<item id="p2" href="xhtml/p-002.xhtml" media-type="application/xhtml+xml" properties="svg" fallback="i2"/>
<item id="p3" href="xhtml/p-003.xhtml" media-type="application/xhtml+xml" properties="svg" fallback="i3"/>`,
	spine: `
<itemref idref="p1" properties="rendition:page-spread-center"/>
<itemref idref="p2" properties="page-spread-left"/>
<itemref idref="p3" properties="page-spread-right"/>
<itemref idref="nav" linear="no"/>`,
	images: map[string][2]int{"image/i-001.png": {9, 13}, "image/i-002.png": {9, 13}, "image/i-003.png": {9, 13}},
}

func TestComicWithImageFallbacks(t *testing.T) {
	publication := parseComic(t, fallbackComic, DivinaSniffingLevelLight)
	m := publication.Manifest

	require.True(t, isDivina(m))
	assert.Equal(t, manifest.Profiles{manifest.ProfileDivina}, m.Metadata.ConformsTo)
	assert.Equal(t, manifest.LayoutFixed, m.Metadata.Layout)
	assert.Equal(t, manifest.RTL, m.Metadata.ReadingProgression)

	require.Equal(t, []string{"OEBPS/image/i-001.png", "OEBPS/image/i-002.png", "OEBPS/image/i-003.png"}, hrefs(m.ReadingOrder))
	cover := m.ReadingOrder[0]
	assert.Equal(t, manifest.Strings{"cover"}, cover.Rels)
	assert.Equal(t, mediatype.PNG.String(), cover.MediaType.String())
	assert.Equal(t, manifest.PageCenter, cover.Properties.Page())
	assert.Equal(t, manifest.PageLeft, m.ReadingOrder[1].Properties.Page())
	assert.Equal(t, manifest.PageRight, m.ReadingOrder[2].Properties.Page())

	// The document of the page is kept as an alternate of its image, without
	// the image as its own alternate.
	require.Len(t, cover.Alternates, 1)
	doc := cover.Alternates[0]
	assert.Equal(t, "OEBPS/xhtml/p-001.xhtml", doc.Href.String())
	assert.Empty(t, doc.Alternates)
	assert.Equal(t, []string{"svg"}, doc.Properties["contains"])
	assert.NotNil(t, m.LinkWithHref(url.MustURLFromString("OEBPS/xhtml/p-002.xhtml")), "documents of pages can still be found")

	// The images of the pages aren't resources anymore.
	assert.ElementsMatch(t, []string{"OEBPS/nav.xhtml", "OEBPS/style/fixed-layout.css"}, hrefs(m.Resources))

	// The navigation points to the images, without the fragments of the documents.
	require.Len(t, m.TableOfContents, 2)
	assert.Equal(t, "OEBPS/image/i-001.png", m.TableOfContents[0].Href.String())
	assert.Equal(t, "OEBPS/image/i-003.png", m.TableOfContents[1].Href.String())
	assert.Equal(t, "Chapter 1", m.TableOfContents[1].Title)

	// One position per image, as for any Divina.
	positions := publication.Positions(t.Context())
	require.Len(t, positions, 3)
	assert.Equal(t, "OEBPS/image/i-002.png", positions[1].Href.String())
	assert.Equal(t, "image/png", positions[1].MediaType.String())
}

func TestComicNotConvertedWithoutSniffing(t *testing.T) {
	publication := parseComic(t, fallbackComic, DivinaSniffingLevelNone)
	m := publication.Manifest
	assert.False(t, m.ConformsTo(manifest.ProfileDivina))
	assert.True(t, m.ConformsTo(manifest.ProfileEPUB))
	assert.Equal(t, "OEBPS/xhtml/p-001.xhtml", m.ReadingOrder[0].Href.String())
}

// svgComic has pages displaying their image in an <svg>, a blank page, and
// the navigation document in the spine.
func svgComic(metadata string) comicEPUB {
	return comicEPUB{
		metadata: metadata,
		manifest: `
<item id="i1" href="image/i-001.png" media-type="image/png" properties="cover-image"/>
<item id="i3" href="image/i-003.png" media-type="image/png"/>
<item id="p1" href="xhtml/p-001.xhtml" media-type="application/xhtml+xml" properties="svg"/>
<item id="p2" href="xhtml/p-002.xhtml" media-type="application/xhtml+xml"/>
<item id="p3" href="xhtml/p-003.xhtml" media-type="application/xhtml+xml" properties="svg"/>`,
		spine: `
<itemref idref="p1"/>
<itemref idref="p2" properties="page-spread-left"/>
<itemref idref="nav"/>
<itemref idref="p3" properties="page-spread-right"/>`,
		files: map[string]string{
			"xhtml/p-001.xhtml": comicPageXHTML("../image/i-001.png"),
			"xhtml/p-002.xhtml": comicBlankXHTML,
			"xhtml/p-003.xhtml": comicPageXHTML("../image/i-003.png"),
		},
		images: map[string][2]int{"image/i-001.png": {9, 13}, "image/i-003.png": {9, 13}},
	}
}

func TestComicSniffed(t *testing.T) {
	publication := parseComic(t, svgComic(`<meta property="rendition:layout">pre-paginated</meta><meta name="book-type" content="comic"/>`), DivinaSniffingLevelHeavy)
	m := publication.Manifest

	require.True(t, isDivina(m))
	require.Equal(t, []string{"OEBPS/image/i-001.png", "OEBPS/xhtml/p-002.xhtml.png", "OEBPS/image/i-003.png"}, hrefs(m.ReadingOrder))
	assert.Equal(t, manifest.Strings{"cover"}, m.ReadingOrder[0].Rels)
	assert.Equal(t, "OEBPS/xhtml/p-001.xhtml", m.ReadingOrder[0].Alternates[0].Href.String())

	// The blank page is generated, of the size of its viewport.
	blank := m.ReadingOrder[1]
	assert.Equal(t, mediatype.PNG.String(), blank.MediaType.String())
	assert.Equal(t, uint(900), blank.Width)
	assert.Equal(t, uint(1350), blank.Height)
	assert.Equal(t, manifest.PageLeft, blank.Properties.Page())
	require.Len(t, blank.Alternates, 1)
	assert.Equal(t, "OEBPS/xhtml/p-002.xhtml", blank.Alternates[0].Href.String())
	res := publication.Get(t.Context(), blank)
	data, rerr := res.Read(t.Context(), 0, 0)
	res.Close()
	require.Nil(t, rerr)
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, image.Config{ColorModel: cfg.ColorModel, Width: 900, Height: 1350}, cfg)

	// Other resources are still served.
	res = publication.Get(t.Context(), m.ReadingOrder[2])
	_, rerr = res.Read(t.Context(), 0, 0)
	res.Close()
	assert.Nil(t, rerr)

	// The navigation document has no image, and isn't a page.
	assert.Contains(t, hrefs(m.Resources), "OEBPS/nav.xhtml")
	assert.Equal(t, "OEBPS/image/i-003.png", m.TableOfContents[1].Href.String())
}

func TestComicNotSniffedAtLightLevel(t *testing.T) {
	publication := parseComic(t, svgComic(`<meta property="rendition:layout">pre-paginated</meta><meta name="book-type" content="comic"/>`), DivinaSniffingLevelLight)
	assert.False(t, publication.Manifest.ConformsTo(manifest.ProfileDivina))
	assert.Equal(t, "OEBPS/xhtml/p-001.xhtml", publication.Manifest.ReadingOrder[0].Href.String())
}

func TestComicSniffedWithoutMetadata(t *testing.T) {
	t.Run("fixed layout of images", func(t *testing.T) {
		publication := parseComic(t, svgComic(`<meta property="rendition:layout">pre-paginated</meta>`), DivinaSniffingLevelHeavy)
		assert.True(t, isDivina(publication.Manifest))
	})

	t.Run("reflowable", func(t *testing.T) {
		publication := parseComic(t, svgComic(``), DivinaSniffingLevelHeavy)
		assert.False(t, publication.Manifest.ConformsTo(manifest.ProfileDivina))
	})

	t.Run("fixed layout with text over an image", func(t *testing.T) {
		e := svgComic(`<meta property="rendition:layout">pre-paginated</meta>`)
		e.files["xhtml/p-003.xhtml"] = strings.Replace(comicPageXHTML("../image/i-003.png"), `</svg>`, `</svg><p class="caption">The end</p>`, 1)
		publication := parseComic(t, e, DivinaSniffingLevelHeavy)
		assert.False(t, publication.Manifest.ConformsTo(manifest.ProfileDivina))

		// The publisher saying it's a comic is enough for the text to be dropped
		e.metadata += `<dc:type>comic</dc:type>`
		publication = parseComic(t, e, DivinaSniffingLevelHeavy)
		assert.True(t, isDivina(publication.Manifest))
	})
}

func TestComicNotConverted(t *testing.T) {
	comic := `<meta property="rendition:layout">pre-paginated</meta><meta name="book-type" content="comic"/>`
	for _, tt := range []struct {
		name   string
		change func(e *comicEPUB)
	}{
		{"text page", func(e *comicEPUB) {
			e.files["xhtml/p-002.xhtml"] = strings.Replace(comicBlankXHTML, `<div class="page"></div>`, `<p>© 2026 Publisher</p>`, 1)
		}},
		{"page whose stylesheet gives it an image", func(e *comicEPUB) {
			e.files["xhtml/p-002.xhtml"] = strings.Replace(comicBlankXHTML, `class="page"`, `class="cover"`, 1)
		}},
		{"image outside the manifest", func(e *comicEPUB) {
			e.files["xhtml/p-003.xhtml"] = comicPageXHTML("../image/i-004.png")
		}},
		{"image which isn't a bitmap", func(e *comicEPUB) {
			e.manifest += `<item id="s" href="image/i-004.svg" media-type="image/svg+xml"/>`
			e.files["xhtml/p-003.xhtml"] = comicPageXHTML("../image/i-004.svg")
		}},
		{"malformed page", func(e *comicEPUB) {
			e.files["xhtml/p-003.xhtml"] = `<html><body><img src="../image/i-003.png"></body></html>`
		}},
		{"missing page", func(e *comicEPUB) {
			delete(e.files, "xhtml/p-003.xhtml")
		}},
		{"generated image taking the place of a resource", func(e *comicEPUB) {
			e.manifest += `<item id="taken" href="xhtml/p-002.xhtml.png" media-type="image/png"/>`
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := svgComic(comic)
			tt.change(&e)
			publication := parseComic(t, e, DivinaSniffingLevelHeavy)
			m := publication.Manifest
			assert.False(t, m.ConformsTo(manifest.ProfileDivina))
			assert.True(t, m.ConformsTo(manifest.ProfileEPUB))
			assert.Equal(t, "OEBPS/xhtml/p-001.xhtml", m.ReadingOrder[0].Href.String())
		})
	}
}

// TestComicOfBitmaps is a comic in the Open Manga Format, whose spine lists
// the images themselves, without any rendition:layout.
func TestComicOfBitmaps(t *testing.T) {
	publication := parseComic(t, comicEPUB{
		prefix:   "omf: http://openmangaformat.org/schema/1.0",
		metadata: `<meta property="omf:version">omf.1.0</meta><meta property="omf:viewport">width=850, height=1200</meta>`,
		manifest: `
<item id="image001" href="images/cover.jpg" media-type="image/jpeg"/>
<item id="image002" href="images/001.jpg" media-type="image/jpeg"/>`,
		spine: `
<itemref idref="image001"/>
<itemref idref="image002" properties="page-spread-right"/>`,
		files: map[string]string{"images/cover.jpg": "jpeg", "images/001.jpg": "jpeg"},
	}, DivinaSniffingLevelLight)
	m := publication.Manifest

	require.True(t, isDivina(m))
	assert.Equal(t, manifest.LayoutFixed, m.Metadata.Layout)
	assert.Equal(t, []string{"OEBPS/images/cover.jpg", "OEBPS/images/001.jpg"}, hrefs(m.ReadingOrder))
	assert.Equal(t, manifest.PageRight, m.ReadingOrder[1].Properties.Page())
	assert.Empty(t, m.ReadingOrder[1].Alternates)
}

func TestComicKeepsEncryptionOfImages(t *testing.T) {
	m := manifest.Manifest{
		Metadata: manifest.Metadata{ConformsTo: manifest.Profiles{manifest.ProfileEPUB}, Layout: manifest.LayoutFixed},
		ReadingOrder: manifest.LinkList{{
			Href:       manifest.MustNewHREFFromString("p.xhtml", false),
			MediaType:  &mediatype.XHTML,
			Properties: manifest.Properties{"page": "left", "encrypted": map[string]any{"algorithm": "a"}},
		}},
	}
	img := manifest.Link{
		Href:       manifest.MustNewHREFFromString("p.jpg", false),
		MediaType:  &mediatype.JPEG,
		Properties: manifest.Properties{"encrypted": map[string]any{"algorithm": "b"}},
	}
	m.Resources = manifest.LinkList{img}
	_, ok := convertToDivina(&m, []comicPage{{link: m.ReadingOrder[0], image: &img}})
	require.True(t, ok)

	page := m.ReadingOrder[0]
	assert.Equal(t, map[string]any{"algorithm": "b"}, page.Properties["encrypted"], "the image keeps its own encryption")
	assert.Equal(t, "left", page.Properties["page"])
	_, hasPage := img.Properties["page"]
	assert.False(t, hasPage, "the properties of the image aren't changed in place")
	assert.Empty(t, m.Resources)
}
