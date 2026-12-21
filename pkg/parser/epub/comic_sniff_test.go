package epub

import (
	"bytes"
	"encoding/xml"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antchfx/xmlquery"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const mangaXHTML1 = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html
 xmlns="http://www.w3.org/1999/xhtml"
 xmlns:epub="http://www.idpf.org/2007/ops"
 xml:lang="ja"
>
<head>
<meta charset="UTF-8"/>
<title>TXkgQ29sZCBDby13b3JrZXIgT2JzZXNzaXZlbHkgTG92ZXMgTWU</title>
<link rel="stylesheet" type="text/css" href="../style/fixed-layout-jp.css"/>
<meta name="viewport" content="width=850, height=1200"/>
</head>
<body>
<div class="main">

<svg xmlns="http://www.w3.org/2000/svg" version="1.1"
 xmlns:xlink="http://www.w3.org/1999/xlink"
 width="100%" height="100%" viewBox="0 0 848 1200">
<image width="850" height="1200" xlink:href="../image/0001.jpg"/>
</svg>

</div>
</body>
</html>
`

const mangaXHTML2 = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml">
  <head>
    <title>TWFyZ2luYWwgT3BlcmF0aW9uIFZvbHVtZSAx</title>
    <meta name="viewport" content="width=1801, height=2560"/>
    <link rel="stylesheet" type="text/css" href="../style/fixed-layout.css"/>
  </head>
  <body>
    <svg xmlns="http://www.w3.org/2000/svg" version="1.1" xmlns:xlink="http://www.w3.org/1999/xlink" width="100%" height="100%" viewBox="0 0 1801 2560">
      <image width="1801" height="2560" xlink:href="../image/i-004.jpg"/>
    </svg>
  </body>
</html>`

const mangaXHTML3 = `<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
	<head>
		<meta charset="utf-8" />
		<meta name="viewport" content="width=1748,height=2480" />
		<title>WWFrdXphJmFwb3M7c19HdWlkZV90b19CYWJ5c2l0dGluZ19Wb2wuXzdfRXB1Yi0x</title>
		<link href="css/idGeneratedStyles.css" rel="stylesheet" type="text/css" />
	</head>
	<body id="something" style="width:1748px;height:2480px">
		<div id="_idContainer000">
			<img class="_idGenObjectAttribute-1 _idGenObjectAttribute-2" src="image/001.jpg" alt="" />
		</div>
	</body>
</html>
`

const mangaXHTML4 = `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
<head>
	<meta charset="utf-8" />
	<title>SW4gQW5vdGhlciBXb3JsZCB3aXRoIE15IFNtYXJ0cGhvbmUsIFZvbC4gMQ</title>
	<link rel="stylesheet" href="css/style.css" type="text/css" />
	<meta name="viewport" content="width=900, height=1350"/>
</head>
<body style="background-color:#ffffff">
	<div class="page">
	</div>
</body>
</html>`

const mangaXHTML5 = `<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:xhtml="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="ja" lang="ja">
<head>
    <meta name="generator" content="JUSTSYSTEMS Ichitaro23"/>
    <meta name="keywords" content=""/>
    <link href="stylesheet.css" rel="stylesheet" type="text/css"/>
    <title>VEhFIE1BR0lDQUwgQ0FUIEdIRUUgVm9sLjIoMS8xMjEp</title>
    <meta name="viewport" content="width=766, height=1087"/>
</head>
<body>
    <div><img src="images/page001.jpg"/></div>
</body>
</html>
`

const mangaXHTML6 = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml">
<head>
<title>UGFnZSBUaGUgRHJvcHMgb2YgR29kLCBWb2x1bWUgMg</title>
<link rel="stylesheet" type="text/css" href="something.css" />
<meta charset="utf-8" />
<meta name="viewport" content="width=1193,height=1672" />
</head>
<body>
<div style="background-image:url(images/something.jpg)">
</div>
</body>
</html>`

// 2.png is just a massive transparent PNG. Thanks InDesign
const mangaXHTML7 = `
<?xml version="1.0" encoding="UTF-8" standalone="no"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
	<head>
		<meta charset="utf-8" />
		<meta name="viewport" content="width=1125,height=1600" />
		<title>R2FjaGFHaXJsczAxX0RpZ2l0YWwoRXB1YiktNQ</title>
		<link href="css/idGeneratedStyles.css" rel="stylesheet" type="text/css" />
	</head>
	<body id="something" style="width:1125px;height:1600px">
		<div id="_idContainer005">
			<img class="_idGenObjectAttribute-1 _idGenObjectAttribute-2" src="image/2.png" alt="" />
		</div>
		<div id="_idContainer006">
			<img class="_idGenObjectAttribute-1 _idGenObjectAttribute-2" src="image/something.png" alt="" />
		</div>
	</body>
</html>
`

func parseTestXHTML(t *testing.T, s string) *xmlquery.Node {
	t.Helper()
	n, err := xmlquery.ParseWithOptions(strings.NewReader(strings.TrimSpace(s)), xmlquery.ParserOptions{
		Decoder: &xmlquery.DecoderOptions{
			Strict: true,
			Entity: xml.HTMLEntity,
		},
	})
	require.NoError(t, err)
	return n
}

func TestFindingFirstImageInHTML(t *testing.T) {
	for _, tt := range []struct {
		name     string
		xhtml    string
		src      string // Empty when no image is expected
		viewport viewport
	}{
		{"SVG with xlink:href", mangaXHTML1, "../image/0001.jpg", viewport{width: 850, height: 1200}},
		{"SVG in body", mangaXHTML2, "../image/i-004.jpg", viewport{width: 1801, height: 2560}},
		{"InDesign image", mangaXHTML3, "image/001.jpg", viewport{width: 1748, height: 2480}},
		{"no image", mangaXHTML4, "", viewport{width: 900, height: 1350}},
		{"img", mangaXHTML5, "images/page001.jpg", viewport{width: 766, height: 1087}},
		{"background-image style", mangaXHTML6, "images/something.jpg", viewport{width: 1193, height: 1672}},
		{"last of the InDesign images", mangaXHTML7, "image/something.png", viewport{width: 1125, height: 1600}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, vp, err := findFirstImageInHtml(parseTestXHTML(t, tt.xhtml))
			if tt.src == "" {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.src, src)
			assert.Equal(t, tt.viewport, vp)
		})
	}
}

func TestFindingFirstImageInHTMLPrefersAnSVGWithAnImage(t *testing.T) {
	// The first <svg> is an icon, without an <image>.
	src, _, err := findFirstImageInHtml(parseTestXHTML(t, `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head><body>
<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><image href="page.jpg"/></svg>
<img src="other.jpg"/>
</body></html>`))
	require.NoError(t, err)
	assert.Equal(t, "page.jpg", src)
}

func TestParseViewport(t *testing.T) {
	for content, want := range map[string]viewport{
		"width=850, height=1200":                                     {850, 1200},
		"width=1748,height=2480":                                     {1748, 2480},
		"height = 1200 ; width = 850":                                {850, 1200},
		"width=760, height=1200 initial-scale=1.0, user-scalable=no": {760, 1200},
		"WIDTH=10, HEIGHT=20":                                        {10, 20},
		"width=device-width, initial-scale=1":                        {},
		"min-width=10, max-height=20":                                {},
		"":                                                           {},
	} {
		assert.Equal(t, want, parseViewport(content), content)
	}
}

// newDivImageSniffer makes a sniffer for a publication out of the page from OTc4MTk3NTMxNjQyNg in testdata. Its stylesheets
// are in a different folder than the page, so an image URL wrongly resolved relative to the page instead of the
// stylesheet can't find the image by coincidence. Only the size of the images matters, so they're blank stand-ins:
// page004.jpg is the size of the page, while page006.jpg is much too small to be one.
func newDivImageSniffer(t *testing.T, strict bool) (*pageSniffer, manifest.Link) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS("./testdata/comic/OTc4MTk3NTMxNjQyNg")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "images"), 0o755))
	for name, bounds := range map[string]image.Rectangle{
		"page004.jpg": image.Rect(0, 0, 1485, 2228),
		"page006.jpg": image.Rect(0, 0, 100, 150),
	} {
		f, err := os.Create(filepath.Join(dir, "images", name))
		require.NoError(t, err)
		require.NoError(t, jpeg.Encode(f, image.NewGray(bounds), nil))
		require.NoError(t, f.Close())
	}

	link := func(href string, mt *mediatype.MediaType) manifest.Link {
		return manifest.Link{Href: manifest.MustNewHREFFromString(href, false), MediaType: mt}
	}
	m := &manifest.Manifest{
		ReadingOrder: manifest.LinkList{
			link("OEBPS/page004.xhtml", &mediatype.XHTML),
		},
		Resources: manifest.LinkList{
			link("OEBPS/css/base.min.css", &mediatype.CSS),
			link("OEBPS/css/page004.css", &mediatype.CSS),
			link("OEBPS/images/page004.jpg", &mediatype.JPEG),
			link("OEBPS/images/page006.jpg", &mediatype.JPEG),
		},
	}
	f := fetcher.NewFileFetcher("OEBPS/", dir)
	t.Cleanup(f.Close)
	return newPageSniffer(f, m, strict), m.ReadingOrder[0]
}

func TestFindDivImage(t *testing.T) {
	ctx := t.Context()
	sniffer, page := newDivImageSniffer(t, false)

	t.Run("found by sniff instead of a blank page", func(t *testing.T) {
		p := comicPage{link: page}
		require.NoError(t, sniffer.sniff(ctx, &p))
		require.NotNil(t, p.image)
		assert.Equal(t, "OEBPS/images/page004.jpg", p.image.Href.String())
		assert.False(t, p.blank.valid())
	})

	t.Run("refused without a sign of a comic, as the page has text", func(t *testing.T) {
		strictSniffer, page := newDivImageSniffer(t, true)
		p := comicPage{link: page}
		assert.ErrorContains(t, strictSniffer.sniff(ctx, &p), "content besides its image")
	})

	bin, err := os.ReadFile("./testdata/comic/OTc4MTk3NTMxNjQyNg/page004.xhtml")
	require.NoError(t, err)
	for _, tt := range []struct {
		name     string
		from, to string // Replaced in page004.xhtml to make the case
		want     string // Href of the image, if one is found
		wantErr  string // Part of the error, if one is expected
	}{
		{name: "page", want: "OEBPS/images/page004.jpg"},
		{name: "image div with other classes", from: `class="verso image"`, to: `class="image recto"`, want: "OEBPS/images/page004.jpg"},
		{name: "no image div", from: `class="verso image"`, to: `class="verso"`},
		{name: "no rule for the image div", from: `id="page004"`, to: `id="page999"`},
		{name: "image too small to be the page", from: `id="page004"`, to: `id="page006"`},
		{name: "image not in publication", from: `id="page004"`, to: `id="page005"`, wantErr: "background-image OEBPS/images/page005.jpg"},
		{name: "stylesheet not in publication", from: `href="css/page004.css"`, to: `href="css/page005.css"`, wantErr: "stylesheet href 'css/page005.css'"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Contains(t, string(bin), tt.from, "test case no longer applies to page004.xhtml")
			n, err := xmlquery.Parse(strings.NewReader(strings.Replace(string(bin), tt.from, tt.to, 1)))
			require.NoError(t, err)

			_, vp, _ := findFirstImageInHtml(n) // The page's viewport, as sniff gets it
			img, err := sniffer.findDivImage(ctx, page, n, vp)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.want == "" {
				assert.Nil(t, img)
			} else if assert.NotNil(t, img) {
				assert.Equal(t, tt.want, img.Href.String())
			}
		})
	}
}

func TestCSSBackgroundImage(t *testing.T) {
	for _, tt := range []struct {
		name, css, want string
	}{
		{"ID rule", `#p1{background-image:url("a.jpg");}`, "a.jpg"},
		{"whitespace and single quotes", "#p1 {\r\n\tbackground-image : url( 'a.jpg' ) ;\r\n}", "a.jpg"},
		{"selector list", `#p0, #p1 {background-image:url(a.jpg)}`, "a.jpg"},
		{"nested in @media", `@media screen { .x{color:red} #p1{background-image:url(a.jpg)} }`, "a.jpg"},
		{"comments", `/* #p1{background-image:url(b.jpg)} */ #p1{/* ; } */background-image:url(a.jpg)}`, "a.jpg"},
		{"last rule wins", `#p1{background-image:url(b.jpg)} #p1{background-image:url(a.jpg)}`, "a.jpg"},
		{"background shorthand", `#p1{background:#fff url(a.jpg) no-repeat}`, "a.jpg"},
		{"other selectors", `#p10{background-image:url(b.jpg)} #p1 .t{background-image:url(b.jpg)}`, ""},
		{"no background-image", `#p1{background-color:#fff;color:red}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, ok := cssBackgroundImage(tt.css, "#p1")
			assert.Equal(t, tt.want, src)
			assert.Equal(t, tt.want != "", ok)
		})
	}
}

func TestFindBackgroundImage(t *testing.T) {
	for style, want := range map[string]string{
		`background-image:url(a.jpg)`:          "a.jpg",
		`background-image: url( "a.jpg" )`:     "a.jpg",
		`width:10px; background: url('a.jpg')`: "a.jpg",
		`background-color:#fff`:                "",
	} {
		n := parseTestXHTML(t, `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head><body><div style="`+strings.ReplaceAll(style, `"`, "&quot;")+`"></div></body></html>`)
		src, ok := findBackgroundImage(n.SelectElement("//body"))
		assert.Equal(t, want, src, style)
		assert.Equal(t, want != "", ok, style)
	}
}

func TestPageHasText(t *testing.T) {
	for body, want := range map[string]bool{
		`<div><img src="a.jpg" alt="Alt text is no text node"/></div>`:                                                           false,
		"<div>\n\t </div><!-- A comment -->":                                                                                     false,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="a.jpg"/><a href="p2.xhtml"><rect width="1" height="1"/></a></svg>`: false,
		`<div><img src="a.jpg"/><p>Once upon a time</p></div>`:                                                                   true,
		`<div><span style="opacity:0;">Hidden text layer</span></div>`:                                                           true,
		`<canvas width="760" height="1200"></canvas>`:                                                                            true,
		`<script src="viewer.js"></script>`:                                                                                      true,
		`<div><![CDATA[Character data]]></div>`:                                                                                  true,
	} {
		n := parseTestXHTML(t, `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head><body>`+body+`</body></html>`)
		assert.Equal(t, want, pageHasText(n.SelectElement("//body")), body)
	}
}

func TestPageNamesMayMatch(t *testing.T) {
	names := newPageNames(parseTestXHTML(t, `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head>
<body class="fxl"><div class="page main" id="p1"></div></body></html>`))
	for selector, want := range map[string]bool{
		"body":            true,
		".page":           true,
		"div.page.main":   true,
		"#p1":             true,
		"body > div#p1":   true,
		".cover div.page": true, // Only the subject is checked
		"*":               true,
		"div:first-child": true,
		"div[data-x]":     true,
		"#p2":             false,
		".cover":          false,
		"img":             false,
		"div.page.cover":  false,
		".page img":       false,
		"@font-face":      false,
		"":                false,
	} {
		assert.Equal(t, want, names.mayMatch(selector), selector)
	}
}

// newBlankPageSniffer makes a sniffer for a publication of a page with the
// given body, linking style.css.
func newBlankPageSniffer(t *testing.T, body, css string) (*pageSniffer, manifest.Link) {
	t.Helper()
	dir := t.TempDir()
	page := `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml">
<head><title>Blank</title><link rel="stylesheet" type="text/css" href="style.css"/><meta name="viewport" content="width=900, height=1350"/></head>
<body>` + body + `</body>
</html>`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "page.xhtml"), []byte(page), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "style.css"), []byte(css), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "page.jpg"), []byte("not decoded"), 0o644))

	m := &manifest.Manifest{
		ReadingOrder: manifest.LinkList{{Href: manifest.MustNewHREFFromString("page.xhtml", false), MediaType: &mediatype.XHTML}},
		Resources: manifest.LinkList{
			{Href: manifest.MustNewHREFFromString("style.css", false), MediaType: &mediatype.CSS},
			{Href: manifest.MustNewHREFFromString("page.jpg", false), MediaType: &mediatype.JPEG},
		},
	}
	f := fetcher.NewFileFetcher("", dir)
	t.Cleanup(f.Close)
	return newPageSniffer(f, m, false), m.ReadingOrder[0]
}

func TestSniffBlankPage(t *testing.T) {
	const (
		blank = iota
		img
		refused
	)
	for _, tt := range []struct {
		name, body, css string
		want            int
	}{
		{"empty body", ``, ``, blank},
		{"empty div", `<div class="page"> </div>`, `.page{width:100%;background-color:#fff}`, blank},
		{"image of another page", `<div class="page"></div>`, `.cover{background-image:url(page.jpg)}`, blank},
		{"image given by the stylesheet", `<div class="page"></div>`, `.page{background-image:url(page.jpg)}`, refused},
		{"image given to the body", ``, `body{background:url(page.jpg)}`, refused},
		{"image given by an inline style", `<div style="background-image:url(page.jpg)"></div>`, ``, img},
		{"text", `<p>Copyright</p>`, ``, refused},
		{"canvas", `<canvas width="900" height="1350"></canvas>`, ``, refused},
		{"horizontal rule", `<hr/>`, ``, refused},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sniffer, link := newBlankPageSniffer(t, tt.body, tt.css)
			p := comicPage{link: link}
			err := sniffer.sniff(t.Context(), &p)
			switch tt.want {
			case blank:
				require.NoError(t, err)
				assert.Equal(t, viewport{width: 900, height: 1350}, p.blank)
				assert.Nil(t, p.image)
			case img:
				require.NoError(t, err)
				assert.False(t, p.blank.valid())
				if assert.NotNil(t, p.image) {
					assert.Equal(t, "page.jpg", p.image.Href.String())
				}
			case refused:
				assert.Error(t, err)
				assert.False(t, p.resolved())
			}
		})
	}
}

func TestBlankPagePNG(t *testing.T) {
	data := blankPagePNG(900, 1350)()
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, "png", format)
	assert.Equal(t, 900, cfg.Width)
	assert.Equal(t, 1350, cfg.Height)
	img, _, err := image.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	r, g, b, _ := img.At(450, 675).RGBA()
	assert.Equal(t, []uint32{0xffff, 0xffff, 0xffff}, []uint32{r, g, b})
	assert.Less(t, len(data), 16*1024, "a blank page should compress well")
}
