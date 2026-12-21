package epub

import (
	"context"
	"image"
	"regexp"
	"slices"
	"strconv"
	"strings"

	// Bitmap decoders, to read the size of the background images of pages.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"

	"github.com/antchfx/xmlquery"
	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
)

// pageSniffer finds the images displayed by the documents of the reading
// order of a comic, by parsing them and their stylesheets.
type pageSniffer struct {
	f fetcher.Fetcher
	m *manifest.Manifest
	// strict is set when nothing says the publication is a comic: a page
	// must then be nothing but its image, without any text it would lose.
	strict bool
	// stylesheets caches the stylesheets read, by their URL, as many pages
	// usually share the same ones.
	stylesheets map[string]stylesheet
}

type stylesheet struct {
	link *manifest.Link
	css  string
	err  error
}

func newPageSniffer(f fetcher.Fetcher, m *manifest.Manifest, strict bool) *pageSniffer {
	return &pageSniffer{f: f, m: m, strict: strict, stylesheets: make(map[string]stylesheet)}
}

// sniff finds the image the page's document displays, or that it is blank,
// or that it is the navigation document, which isn't a page. It returns an
// error when the document can't be made into a page.
func (s *pageSniffer) sniff(ctx context.Context, page *comicPage) error {
	l := page.link
	if l.MediaType == nil || !l.MediaType.IsHTML() {
		return errors.Errorf("can't search for an image in %s, which isn't HTML", l.Href)
	}
	if _, ok := l.Properties["encrypted"]; ok {
		// It can't be read before the protection of the publication is
		// unlocked, which happens after parsing.
		return errors.Errorf("can't search for an image in %s, which is encrypted", l.Href)
	}

	res := s.f.Get(ctx, l)
	n, rerr := fetcher.ReadResourceAsXMLUpTo(ctx, res, MaxDocumentSize)
	res.Close()
	if rerr != nil {
		return errors.Wrapf(rerr, "failed reading HTML resource %s", l.Href)
	}

	img, vp, err := findFirstImageInHtml(n)
	if err == nil && s.strict && pageHasText(n.SelectElement("//body")) {
		return errors.Errorf("HTML resource %s has content besides its image", l.Href)
	}
	if err != nil {
		// Has to come before the blank page check, since these pages have a viewport too
		ilink, ierr := s.findDivImage(ctx, l, n, vp)
		if ierr != nil {
			return ierr
		}
		if ilink != nil {
			if s.strict && pageHasText(n.SelectElement("//body")) {
				return errors.Errorf("HTML resource %s has content besides its image", l.Href)
			}
			page.image = ilink
			return nil
		}

		blank, berr := s.isBlankPage(ctx, l, n, vp)
		if berr != nil {
			return berr
		}
		if blank {
			page.blank = vp
			return nil
		}

		if slices.Contains(l.Rels, "contents") {
			// Skip TOC pages inserted in manga that have no image in them (Sekai Project likes this)
			page.skip = true
			return nil
		}
		return errors.Wrapf(err, "failed finding image in HTML resource %s", l.Href)
	}

	iurl, err := resolveHref(l.Href, img)
	if err != nil {
		return errors.Wrapf(err, "failed parsing image href '%s' in HTML resource %s", img, l.Href)
	}
	ilink := s.m.LinkWithHref(iurl)
	if ilink == nil {
		return errors.Errorf("image href '%s' in HTML resource %s does not match any link in the publication", img, l.Href)
	}
	if ilink.MediaType == nil || !ilink.MediaType.IsBitmap() {
		return errors.Errorf("image href '%s' in HTML resource %s is not a bitmap", img, l.Href)
	}
	page.image = ilink
	return nil
}

// resolveHref resolves an href found in the document at base.
func resolveHref(base manifest.HREF, href string) (url.URL, error) {
	u, err := url.FromEPUBHref(href)
	if err != nil {
		return nil, err
	}
	b := base.Resolve(nil, nil)
	if b == nil {
		return nil, errors.New("the base of the href can't be resolved")
	}
	return b.Resolve(u), nil
}

type viewport struct {
	width  int
	height int
}

func (v viewport) valid() bool {
	return v.width > 0 && v.height > 0
}

var viewportDimensionRe = regexp.MustCompile(`(?i)(?:^|[\s,;])(width|height)\s*=\s*(\d+)`)

// parseViewport parses the width and height of the content of a viewport
// <meta>, such as "width=850, height=1200". Values which aren't a number of
// pixels, such as "device-width", are ignored.
func parseViewport(content string) viewport {
	var vp viewport
	for _, m := range viewportDimensionRe.FindAllStringSubmatch(content, -1) {
		v, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		if strings.EqualFold(m[1], "width") {
			vp.width = v
		} else {
			vp.height = v
		}
	}
	return vp
}

// findFirstImageInHtml returns the href of the image displayed by an HTML
// document, as written in it, and the document's viewport. Images in an
// <svg> come first, then <img> elements, then a background-image set in the
// style attribute of an element.
func findFirstImageInHtml(n *xmlquery.Node) (string, viewport, error) {
	vp := viewport{}
	head := n.SelectElement("//head")
	if head == nil {
		return "", vp, errors.New("HTML document does not have a head element")
	}
	if meta := head.SelectElement(".//meta[@name='viewport']"); meta != nil {
		vp = parseViewport(meta.SelectAttr("content"))
	}

	body := n.SelectElement("//body")
	if body == nil {
		return "", vp, errors.New("HTML document does not have a body element")
	}

	// <image> in an <svg>
	if image := body.SelectElement(".//svg//image"); image != nil {
		for _, attr := range image.Attr {
			// xlink:href in SVG 1.1, href in SVG 2
			if attr.Name.Local == "href" && attr.Value != "" {
				return attr.Value, vp, nil
			}
		}
		return "", vp, errors.New("<image> element in <svg> in HTML document does not have an href attribute")
	}

	// Fallback to <img>
	if imgs := body.SelectElements(".//img"); len(imgs) > 0 {
		img := imgs[0]
		for class := range strings.FieldsSeq(img.SelectAttr("class")) {
			if strings.HasPrefix(class, "_idGenObjectAttribute-") {
				// EPUB exported from InDesign. We need to choose the *last* image in the body
				img = imgs[len(imgs)-1]
				break
			}
		}
		src := img.SelectAttr("src")
		if src == "" {
			return "", vp, errors.New("<img> element in HTML document does not have a src attribute")
		}
		return src, vp, nil
	}

	// Fallback to background-image in style attribute
	if src, ok := findBackgroundImage(body); ok {
		return src, vp, nil
	}
	return "", vp, errors.New("no image found in HTML document")
}

// findBackgroundImage searches for a background image set in the style
// attributes of the element or its descendants, returning its URL and true
// if one is found.
func findBackgroundImage(n *xmlquery.Node) (string, bool) {
	for _, node := range xmlquery.Find(n, "descendant-or-self::*[@style]") {
		if src, ok := declarationsBackgroundImage(node.SelectAttr("style")); ok {
			return src, true
		}
	}
	return "", false
}

// textlessElements are the elements a page without any content may hold:
// containers, which display nothing by themselves.
var textlessElements = map[string]struct{}{
	"div": {}, "span": {}, "p": {}, "br": {}, "a": {},
	"section": {}, "article": {}, "main": {}, "header": {}, "footer": {}, "nav": {},
}

// interactiveElements display content which an image can't replace.
var interactiveElements = map[string]struct{}{
	"script": {}, "noscript": {}, "canvas": {}, "video": {}, "audio": {}, "iframe": {},
	"object": {}, "embed": {}, "form": {}, "input": {}, "textarea": {}, "select": {},
	"button": {}, "math": {},
}

// pageHasText reports whether the element holds text, or interactive content,
// which would be lost if the page were replaced by its image.
func pageHasText(n *xmlquery.Node) bool {
	if n == nil {
		return false
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case xmlquery.TextNode, xmlquery.CharDataNode:
			if strings.TrimSpace(c.Data) != "" {
				return true
			}
		case xmlquery.ElementNode:
			if _, ok := interactiveElements[strings.ToLower(c.Data)]; ok {
				return true
			}
			if pageHasText(c) {
				return true
			}
		}
	}
	return false
}

// pageIsEmpty reports whether the element displays nothing: it holds no
// text, and only empty containers, none of them styled with an image.
func pageIsEmpty(n *xmlquery.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch c.Type {
		case xmlquery.TextNode, xmlquery.CharDataNode:
			if strings.TrimSpace(c.Data) != "" {
				return false
			}
		case xmlquery.ElementNode:
			if _, ok := textlessElements[strings.ToLower(c.Data)]; !ok {
				return false
			}
			if strings.Contains(strings.ToLower(c.SelectAttr("style")), "url(") {
				return false
			}
			if !pageIsEmpty(c) {
				return false
			}
		}
	}
	return true
}

// isBlankPage reports whether the document is a page of the size of its
// viewport which displays nothing, not even an image its stylesheets would
// give it.
func (s *pageSniffer) isBlankPage(ctx context.Context, l manifest.Link, n *xmlquery.Node, vp viewport) (bool, error) {
	if !vp.valid() || vp.width > maxBlankPageSide || vp.height > maxBlankPageSide {
		return false, nil
	}
	body := n.SelectElement("//body")
	if body == nil || !pageIsEmpty(body) {
		return false, nil
	}
	if html := n.SelectElement("//html"); html != nil && strings.Contains(strings.ToLower(html.SelectAttr("style")+body.SelectAttr("style")), "url(") {
		return false, nil
	}

	names := newPageNames(n)
	var sheets []string
	for _, style := range n.SelectElements("//style") {
		sheets = append(sheets, style.InnerText())
	}
	for _, link := range n.SelectElements("//link[@rel='stylesheet'][@href]") {
		sheet, err := s.stylesheet(ctx, l, link.SelectAttr("href"))
		if err != nil {
			return false, err
		}
		sheets = append(sheets, sheet.css)
	}
	for _, css := range sheets {
		if cssMayGiveImage(css, names.mayMatch) {
			return false, nil
		}
	}
	return true, nil
}

// stylesheet reads the stylesheet linked with href by the document l.
func (s *pageSniffer) stylesheet(ctx context.Context, l manifest.Link, href string) (stylesheet, error) {
	surl, err := resolveHref(l.Href, href)
	if err != nil {
		return stylesheet{}, errors.Wrapf(err, "failed parsing stylesheet href '%s' in HTML resource %s", href, l.Href)
	}
	key := surl.Normalize().String()
	if sheet, ok := s.stylesheets[key]; ok {
		return sheet, sheet.err
	}

	var sheet stylesheet
	sheet.link = s.m.LinkWithHref(surl)
	if sheet.link == nil {
		sheet.err = errors.Errorf("stylesheet href '%s' in HTML resource %s does not match any link in the publication", href, l.Href)
	} else {
		res := s.f.Get(ctx, *sheet.link)
		bin, rerr := fetcher.ReadResourceUpTo(ctx, res, MaxDocumentSize)
		res.Close()
		if rerr != nil {
			sheet.err = errors.Wrapf(rerr, "failed reading stylesheet %s", sheet.link.Href)
		} else {
			sheet.css = string(bin)
		}
	}
	if ctx.Err() == nil {
		s.stylesheets[key] = sheet
	}
	return sheet, sheet.err
}

// findDivImage deals with very irritating markup of pdf2htmlEX-generated FXL publications
// whose page is a background-image in a div in the page. Present in these Yen Press TRPG EPUBs.
// The image is set by the div's ID selector in one of the stylesheets the page links to:
// #page320{background-image:url("../images/page320.jpg");}
// Returns nil if the page has no such div, none of its stylesheets set an image for it,
// or the image is too small to be the page itself.
func (s *pageSniffer) findDivImage(ctx context.Context, l manifest.Link, n *xmlquery.Node, vp viewport) (*manifest.Link, error) {
	// <div class="verso image" id="page320">, matched by its image class alone in case other pages have other classes
	idiv := n.SelectElement("//div[contains(concat(' ', normalize-space(@class), ' '), ' image ')]")
	if idiv == nil {
		return nil, nil
	}

	id := idiv.SelectAttr("id")
	if id == "" {
		return nil, nil
	}
	imageSelector := "#" + id

	// All the stylesheets are searched because, like in the cascade, a later one overrides an earlier one
	var iurl url.URL
	for _, link := range n.SelectElements("//link[@rel='stylesheet'][@href]") {
		sheet, err := s.stylesheet(ctx, l, link.SelectAttr("href"))
		if err != nil {
			return nil, err
		}

		src, ok := cssBackgroundImage(sheet.css, imageSelector)
		if !ok {
			continue
		}
		iurl, err = resolveHref(sheet.link.Href, src) // Relative to the stylesheet, not the page
		if err != nil {
			return nil, errors.Wrapf(err, "failed parsing background-image '%s' of %s in stylesheet %s", src, imageSelector, sheet.link.Href)
		}
	}
	if iurl == nil {
		return nil, nil
	}

	ilink := s.m.LinkWithHref(iurl)
	if ilink == nil {
		return nil, errors.Errorf("background-image %s of %s in HTML resource %s does not match any link in the publication", iurl, imageSelector, l.Href)
	}
	if ilink.MediaType == nil || !ilink.MediaType.IsBitmap() {
		return nil, errors.Errorf("background-image %s of %s in HTML resource %s is not a bitmap", iurl, imageSelector, l.Href)
	}

	// Make sure it's the image of the page, and not something much smaller that happens to be the div's background.
	// A page without a viewport has no size to compare with, so its image isn't checked
	width, height, err := s.imageSize(ctx, *ilink)
	if err != nil {
		return nil, errors.Wrapf(err, "failed reading dimensions of background-image %s of %s in HTML resource %s", ilink.Href, imageSelector, l.Href)
	}
	if width < vp.width/2 || height < vp.height/2 {
		return nil, nil
	}
	return ilink, nil
}

// imageSize reads the dimensions of an image in the publication from its header, without reading the rest of it
func (s *pageSniffer) imageSize(ctx context.Context, l manifest.Link) (int, int, error) {
	res := s.f.Get(ctx, l)
	defer res.Close()
	cfg, _, err := image.DecodeConfig(fetcher.NewResourceReadSeeker(res))
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	// A rule's selector list and declarations. Rules nested in at-rules like @media match as well
	cssRuleRe = regexp.MustCompile(`([^{};]*)\{([^{}]*)\}`)
	cssURLRe  = regexp.MustCompile(`url\(\s*["']?([^"')]+?)["']?\s*\)`)
)

// cssRules calls fn with the selector list and the declarations of each rule
// of the stylesheet.
func cssRules(css string, fn func(selectors, declarations string)) {
	for _, rule := range cssRuleRe.FindAllStringSubmatch(cssCommentRe.ReplaceAllString(css, ""), -1) {
		fn(rule[1], rule[2])
	}
}

// declarationsBackgroundImage returns the url() of the background image set
// by a list of declarations, by background-image or the background shorthand.
// If more than one declaration sets it, the last one wins.
func declarationsBackgroundImage(declarations string) (string, bool) {
	var src string
	for declaration := range strings.SplitSeq(declarations, ";") {
		property, value, _ := strings.Cut(declaration, ":")
		property = strings.TrimSpace(property)
		if !strings.EqualFold(property, "background-image") && !strings.EqualFold(property, "background") {
			continue
		}
		if m := cssURLRe.FindStringSubmatch(value); m != nil {
			src = m[1]
		}
	}
	return src, src != ""
}

// cssBackgroundImage returns the url() of the background-image set by the stylesheet's rules for selector.
// If more than one rule sets it, the last one wins, as it would in the cascade.
func cssBackgroundImage(css, selector string) (string, bool) {
	isSelector := func(s string) bool { return strings.TrimSpace(s) == selector }
	var src string
	cssRules(css, func(selectors, declarations string) {
		if !slices.ContainsFunc(strings.Split(selectors, ","), isSelector) {
			return
		}
		if s, ok := declarationsBackgroundImage(declarations); ok {
			src = s
		}
	})
	return src, src != ""
}

// cssMayGiveImage reports whether a rule of the stylesheet sets a background
// image for a selector which mayMatch says may match.
func cssMayGiveImage(css string, mayMatch func(selector string) bool) bool {
	found := false
	cssRules(css, func(selectors, declarations string) {
		if found {
			return
		}
		if _, ok := declarationsBackgroundImage(declarations); !ok {
			return
		}
		found = slices.ContainsFunc(strings.Split(selectors, ","), mayMatch)
	})
	return found
}

// pageNames are the element names, classes and IDs used in a document.
type pageNames struct {
	tags, classes, ids map[string]struct{}
}

func newPageNames(n *xmlquery.Node) pageNames {
	names := pageNames{
		tags:    make(map[string]struct{}),
		classes: make(map[string]struct{}),
		ids:     make(map[string]struct{}),
	}
	for _, el := range xmlquery.Find(n, "//*") {
		names.tags[strings.ToLower(el.Data)] = struct{}{}
		for class := range strings.FieldsSeq(el.SelectAttr("class")) {
			names.classes[class] = struct{}{}
		}
		if id := el.SelectAttr("id"); id != "" {
			names.ids[id] = struct{}{}
		}
	}
	return names
}

var (
	cssCombinatorRe     = regexp.MustCompile(`\s*[\s>+~]\s*`)
	cssSimpleSelectorRe = regexp.MustCompile(`([.#]?)(-?[_a-zA-Z][-_a-zA-Z0-9]*)`)
)

// mayMatch reports whether a selector may match an element of the document.
// Only the compound selector of its subject is checked: its element name,
// classes and IDs must be used in the document. A selector with more than
// those is taken to match.
func (names pageNames) mayMatch(selector string) bool {
	parts := cssCombinatorRe.Split(strings.TrimSpace(selector), -1)
	subject := parts[len(parts)-1]
	if subject == "" || strings.HasPrefix(subject, "@") {
		return false
	}
	if strings.ContainsAny(subject, `*[:\`) {
		return true
	}
	for _, m := range cssSimpleSelectorRe.FindAllStringSubmatch(subject, -1) {
		var set map[string]struct{}
		name := m[2]
		switch m[1] {
		case "#":
			set = names.ids
		case ".":
			set = names.classes
		default:
			set, name = names.tags, strings.ToLower(name)
		}
		if _, ok := set[name]; !ok {
			return false
		}
	}
	return true
}
