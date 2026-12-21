package image

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/readium/go-toolkit/pkg/manifest"
	"golang.org/x/net/html/charset"
)

// ComicInfoMetadataPrefix is the URI prefix used for unmapped ComicInfo.xml
// fields stored in [manifest.Metadata.OtherMetadata].
const ComicInfoMetadataPrefix = "https://anansi-project.github.io/docs/comicinfo/documentation#"

// SchemaTypeComicIssue is the Schema.org @type URI assigned to publications
// described by ComicInfo.xml.
const SchemaTypeComicIssue = "https://schema.org/ComicIssue"

// ComicInfoManga represents the <Manga> element values defined by ComicInfo.
type ComicInfoManga string

const (
	MangaUnknown           ComicInfoManga = "Unknown"
	MangaNo                ComicInfoManga = "No"
	MangaYes               ComicInfoManga = "Yes"
	MangaYesAndRightToLeft ComicInfoManga = "YesAndRightToLeft"
)

func parseComicInfoManga(raw string) ComicInfoManga {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "unknown":
		return MangaUnknown
	case "no":
		return MangaNo
	case "yes":
		return MangaYes
	case "yesandrighttoleft":
		return MangaYesAndRightToLeft
	default:
		return ""
	}
}

// ComicPageType represents the Type attribute values on a <Page> element in
// ComicInfo.xml.
type ComicPageType string

const (
	PageTypeFrontCover    ComicPageType = "FrontCover"
	PageTypeInnerCover    ComicPageType = "InnerCover"
	PageTypeRoundup       ComicPageType = "Roundup"
	PageTypeStory         ComicPageType = "Story"
	PageTypeAdvertisement ComicPageType = "Advertisement"
	PageTypeEditorial     ComicPageType = "Editorial"
	PageTypeLetters       ComicPageType = "Letters"
	PageTypePreview       ComicPageType = "Preview"
	PageTypeBackCover     ComicPageType = "BackCover"
	PageTypeOther         ComicPageType = "Other"
	PageTypeDeleted       ComicPageType = "Deleted"
)

func parseComicPageType(raw string) (ComicPageType, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "frontcover":
		return PageTypeFrontCover, true
	case "innercover":
		return PageTypeInnerCover, true
	case "roundup":
		return PageTypeRoundup, true
	case "story":
		return PageTypeStory, true
	case "advertisement":
		return PageTypeAdvertisement, true
	case "editorial":
		return PageTypeEditorial, true
	case "letters":
		return PageTypeLetters, true
	case "preview":
		return PageTypePreview, true
	case "backcover":
		return PageTypeBackCover, true
	case "other":
		return PageTypeOther, true
	case "deleted", "delete":
		return PageTypeDeleted, true
	default:
		return "", false
	}
}

// ComicPageInfo holds per-page metadata parsed from a <Page> element inside
// <Pages>.
type ComicPageInfo struct {
	// Image is the zero-based index of this page in the reading order.
	Image int
	// Type is the primary page type, if any.
	Type ComicPageType
	// Types holds all page types when the Type attribute lists multiple
	// space-separated values per ComicInfo.xsd.
	Types []ComicPageType
	// DoublePage indicates whether the page is a double-page spread.
	DoublePage *bool
	// ImageSize is the file size in bytes, when declared.
	ImageSize *int64
	// Key is the optional page key/identifier.
	Key string
	// Bookmark is the optional bookmark/chapter title for this page.
	Bookmark string
	// ImageWidth is the page image width in pixels, when declared.
	ImageWidth *int
	// ImageHeight is the page image height in pixels, when declared.
	ImageHeight *int
}

// HasType reports whether the page carries the given ComicPageType.
func (p ComicPageInfo) HasType(t ComicPageType) bool {
	if p.Type == t {
		return true
	}
	return slices.Contains(p.Types, t)
}

// ComicInfo is the parsed representation of a ComicInfo.xml document
// (https://anansi-project.github.io/docs/comicinfo/documentation).
//
// Fields that map directly to Readium Web Publication Manifest metadata are
// exposed as struct fields; all other non-empty elements are preserved in
// OtherMetadata keyed by their XML tag name.
type ComicInfo struct {
	Title           string
	Series          string
	Number          string
	AlternateSeries string
	AlternateNumber string
	Summary         string
	Publisher       string
	Imprint         string
	Year            *int
	Month           *int
	Day             *int
	LanguageISO     string
	GTIN            string
	AgeRating       string
	Web             []string

	Writers      []string
	Pencillers   []string
	Inkers       []string
	Colorists    []string
	Letterers    []string
	CoverArtists []string
	Editors      []string
	Translators  []string

	Genres []string
	Tags   []string
	Manga  ComicInfoManga
	Pages  []ComicPageInfo

	// OtherMetadata holds all non-empty elements not directly mapped to RWPM
	// or Schema.org properties (e.g., "Volume", "Count", "Notes", "Characters").
	OtherMetadata map[string]string
}

// FirstPageWithType returns the first page entry declaring the given type, or
// nil when none matches.
func (c *ComicInfo) FirstPageWithType(t ComicPageType) *ComicPageInfo {
	if c == nil {
		return nil
	}
	for i := range c.Pages {
		if c.Pages[i].HasType(t) {
			return &c.Pages[i]
		}
	}
	return nil
}

// ToMetadata converts the parsed ComicInfo into a Readium Web Publication
// Manifest [manifest.Metadata].
func (c *ComicInfo) ToMetadata() manifest.Metadata {
	var m manifest.Metadata
	if c == nil {
		return m
	}

	m.Type = SchemaTypeComicIssue
	m.Identifier = c.GTIN
	if c.Title != "" {
		m.LocalizedTitle = manifest.NewLocalizedStringFromString(c.Title)
	}
	m.Description = c.Summary

	if c.Year != nil && *c.Year > 0 {
		month := 1
		if c.Month != nil && *c.Month >= 1 && *c.Month <= 12 {
			month = *c.Month
		}
		day := 1
		if c.Day != nil && *c.Day >= 1 && *c.Day <= 31 {
			day = *c.Day
		}
		t := time.Date(*c.Year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
		// Guard against rollover dates such as February 31.
		if t.Year() == *c.Year && int(t.Month()) == month && t.Day() == day {
			m.Published = &t
		} else {
			t = time.Date(*c.Year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
			m.Published = &t
		}
	}

	if c.LanguageISO != "" {
		m.Languages = manifest.Strings{c.LanguageISO}
	}

	if len(c.Genres) > 0 {
		m.Subjects = make([]manifest.Subject, 0, len(c.Genres))
		for _, g := range c.Genres {
			m.Subjects = append(m.Subjects, manifest.Subject{
				LocalizedName: manifest.NewLocalizedStringFromString(g),
			})
		}
	}

	m.Authors = contributorsFromNames(c.Writers, nil)
	m.Translators = contributorsFromNames(c.Translators, nil)
	m.Editors = contributorsFromNames(c.Editors, nil)
	m.Letterers = contributorsFromNames(c.Letterers, nil)
	m.Pencilers = contributorsFromNames(c.Pencillers, nil)
	m.Colorists = contributorsFromNames(c.Colorists, nil)
	m.Inkers = contributorsFromNames(c.Inkers, nil)
	m.Contributors = contributorsFromNames(c.CoverArtists, manifest.Strings{"cov"})

	if c.Publisher != "" {
		m.Publishers = manifest.Contributors{{
			LocalizedName: manifest.NewLocalizedStringFromString(c.Publisher),
		}}
	}
	if c.Imprint != "" {
		m.Imprints = manifest.Contributors{{
			LocalizedName: manifest.NewLocalizedStringFromString(c.Imprint),
		}}
	}

	if c.Manga == MangaYesAndRightToLeft {
		m.ReadingProgression = manifest.RTL
	}

	var series manifest.Collections
	if c.Series != "" {
		series = append(series, manifest.Collection{
			LocalizedName: manifest.NewLocalizedStringFromString(c.Series),
			Position:      parsePosition(c.Number),
		})
	}
	altPos := parsePosition(c.AlternateNumber)
	if c.AlternateSeries != "" {
		series = append(series, manifest.Collection{
			LocalizedName: manifest.NewLocalizedStringFromString(c.AlternateSeries),
			Position:      altPos,
		})
	}
	if len(series) > 0 {
		m.BelongsTo = map[string]manifest.Collections{
			"series": series,
		}
	}

	setOther := func(k string, v any) {
		if m.OtherMetadata == nil {
			m.OtherMetadata = make(map[string]any)
		}
		m.OtherMetadata[k] = v
	}

	for k, v := range c.OtherMetadata {
		lower := strings.ToLower(k)
		switch lower {
		case "characters", "teams", "locations", "seriesgroup", "storyarc":
			if items := splitComma(v); len(items) > 0 {
				setOther(ComicInfoMetadataPrefix+lower, stringOrSlice(items))
			}
		case "storyarcnumber":
			if items := splitCommaKeepDups(v); len(items) > 0 {
				setOther(ComicInfoMetadataPrefix+lower, stringOrSlice(items))
			}
		default:
			setOther(ComicInfoMetadataPrefix+lower, v)
		}
	}

	// Schema.org properties valid on https://schema.org/ComicIssue (using the
	// "schema:" prefix defined in the RWPM default JSON-LD context).
	if c.Number != "" {
		setOther("schema:issueNumber", c.Number)
	}
	if c.AgeRating != "" {
		setOther("schema:contentRating", c.AgeRating)
	}
	if len(c.Web) > 0 {
		setOther("schema:sameAs", stringOrSlice(c.Web))
	}
	if len(c.Tags) > 0 {
		setOther("schema:keywords", stringOrSlice(c.Tags))
	}
	if c.AlternateNumber != "" && (c.AlternateSeries == "" || altPos == nil) {
		setOther(ComicInfoMetadataPrefix+"alternatenumber", c.AlternateNumber)
	}

	return m
}

func stringOrSlice(items []string) any {
	if len(items) == 1 {
		return items[0]
	}
	return items
}

func contributorsFromNames(names []string, roles manifest.Strings) manifest.Contributors {
	if len(names) == 0 {
		return nil
	}
	out := make(manifest.Contributors, 0, len(names))
	for _, n := range names {
		c := manifest.Contributor{
			LocalizedName: manifest.NewLocalizedStringFromString(n),
		}
		if len(roles) > 0 {
			c.Roles = roles
		}
		out = append(out, c)
	}
	return out
}

var vulgarFractions = map[rune]float64{
	'¼': 0.25,
	'½': 0.5,
	'¾': 0.75,
	'⅐': 1.0 / 7.0,
	'⅑': 1.0 / 9.0,
	'⅒': 0.1,
	'⅓': 1.0 / 3.0,
	'⅔': 2.0 / 3.0,
	'⅕': 0.2,
	'⅖': 0.4,
	'⅗': 0.6,
	'⅘': 0.8,
	'⅙': 1.0 / 6.0,
	'⅚': 5.0 / 6.0,
	'⅛': 0.125,
	'⅜': 0.375,
	'⅝': 0.625,
	'⅞': 0.875,
}

func parsePosition(raw string) *float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
		return &v
	}

	last, size := utf8.DecodeLastRuneInString(raw)
	frac, ok := vulgarFractions[last]
	if !ok {
		return nil
	}
	prefix := strings.TrimSpace(raw[:len(raw)-size])
	neg := false
	if prefix != "" {
		switch prefix[0] {
		case '-':
			neg = true
			prefix = prefix[1:]
		case '+':
			prefix = prefix[1:]
		}
	}
	v := frac
	if prefix != "" {
		whole, err := strconv.ParseUint(prefix, 10, 64)
		if err != nil {
			return nil
		}
		v = float64(whole) + frac
	}
	if neg {
		v = -v
	}
	return &v
}

func deduplicateStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, it := range items {
		if _, dup := seen[it]; dup {
			continue
		}
		seen[it] = struct{}{}
		out = append(out, it)
	}
	return out
}

func splitCommaRaw(raw string) []string {
	var parts []string
	start := 0
	depth := 0
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, raw[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 {
		// Unbalanced parentheses: fall back to plain comma splitting.
		return strings.Split(raw, ",")
	}
	return append(parts, raw[start:])
}

func splitCommaKeepDups(raw string) []string {
	parts := splitCommaRaw(raw)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitComma(raw string) []string {
	return deduplicateStrings(splitCommaKeepDups(raw))
}

// normalizeLanguageTag applies BCP 47 (RFC 5646 §2.1.1) case conventions:
// primary language subtags are lowercased, 4-letter script subtags are
// Title-Cased, and 2-letter region subtags are UPPERCASED (until any singleton
// subtag such as "x-" or "u-").
func normalizeLanguageTag(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	subtags := strings.Split(raw, "-")
	inExtension := false
	for i, st := range subtags {
		if i == 0 || inExtension {
			subtags[i] = strings.ToLower(st)
			continue
		}
		if len(st) == 1 {
			inExtension = true
			subtags[i] = strings.ToLower(st)
			continue
		}
		if isASCIIAlpha(st) {
			switch len(st) {
			case 2:
				subtags[i] = strings.ToUpper(st)
			case 4:
				subtags[i] = strings.ToUpper(st[:1]) + strings.ToLower(st[1:])
			default:
				subtags[i] = strings.ToLower(st)
			}
		} else {
			subtags[i] = strings.ToLower(st)
		}
	}
	return strings.Join(subtags, "-")
}

func isASCIIAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return len(s) > 0
}

// ParseComicInfo parses ComicInfo.xml bytes into a [ComicInfo].
func ParseComicInfo(data []byte) (*ComicInfo, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = charset.NewReaderLabel

	// Advance to the root StartElement.
	var root xml.StartElement
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok {
			root = se
			break
		}
	}
	if root.Name.Local != "ComicInfo" {
		return nil, errors.New("ComicInfo.xml root element is not <ComicInfo>")
	}

	ci := &ComicInfo{}
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return ci, nil
		case xml.StartElement:
			tag := t.Name.Local
			if tag == "Pages" {
				pages, err := parseComicInfoPages(dec)
				if err != nil {
					return nil, err
				}
				ci.Pages = pages
				continue
			}

			var rawText string
			if err := dec.DecodeElement(&rawText, &t); err != nil {
				return nil, err
			}
			val := strings.TrimSpace(rawText)
			if val == "" {
				continue
			}

			switch tag {
			// Core metadata
			case "AgeRating":
				ci.AgeRating = val
			case "AlternateNumber":
				ci.AlternateNumber = val
			case "AlternateSeries":
				ci.AlternateSeries = val
			case "Day":
				if v, err := strconv.Atoi(val); err == nil && v > 0 {
					ci.Day = &v
				}
			case "GTIN":
				ci.GTIN = val
			case "Genre":
				ci.Genres = splitComma(val)
			case "Imprint":
				ci.Imprint = val
			case "LanguageISO":
				ci.LanguageISO = normalizeLanguageTag(val)
			case "Manga":
				ci.Manga = parseComicInfoManga(val)
			case "Month":
				if v, err := strconv.Atoi(val); err == nil && v > 0 {
					ci.Month = &v
				}
			case "Number":
				ci.Number = val
			case "Publisher":
				ci.Publisher = val
			case "Series":
				ci.Series = val
			case "Summary":
				ci.Summary = val
			case "Tags":
				ci.Tags = splitComma(val)
			case "Title":
				ci.Title = val
			case "Web":
				ci.Web = deduplicateStrings(strings.Fields(val))
			case "Year":
				if v, err := strconv.Atoi(val); err == nil && v > 0 {
					ci.Year = &v
				}

			// Contributors
			case "Colorist":
				ci.Colorists = splitComma(val)
			case "CoverArtist":
				ci.CoverArtists = splitComma(val)
			case "Editor":
				ci.Editors = splitComma(val)
			case "Inker":
				ci.Inkers = splitComma(val)
			case "Letterer":
				ci.Letterers = splitComma(val)
			case "Penciller":
				ci.Pencillers = splitComma(val)
			case "Translator":
				ci.Translators = splitComma(val)
			case "Writer":
				ci.Writers = splitComma(val)

			// Everything else is preserved in OtherMetadata.
			default:
				if ci.OtherMetadata == nil {
					ci.OtherMetadata = make(map[string]string)
				}
				ci.OtherMetadata[tag] = val
			}
		}
	}

	return ci, nil
}

func parseComicInfoPages(dec *xml.Decoder) ([]ComicPageInfo, error) {
	var pages []ComicPageInfo
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return pages, nil
		case xml.StartElement:
			if t.Name.Local == "Page" {
				if p, ok := parseComicPageInfo(t.Attr); ok {
					pages = append(pages, p)
				}
			}
			if err := dec.Skip(); err != nil {
				return nil, err
			}
		}
	}
}

func parseComicPageInfo(attrs []xml.Attr) (ComicPageInfo, bool) {
	var (
		hasImage bool
		info     ComicPageInfo
	)
	for _, a := range attrs {
		val := strings.TrimSpace(a.Value)
		switch a.Name.Local {
		case "Image":
			if v, err := strconv.Atoi(val); err == nil {
				info.Image = v
				hasImage = true
			}
		case "Type":
			for _, part := range strings.Fields(val) {
				if pt, ok := parseComicPageType(part); ok {
					if info.Type == "" {
						info.Type = pt
					}
					info.Types = append(info.Types, pt)
				}
			}
		case "DoublePage":
			switch strings.ToLower(val) {
			case "true", "1":
				b := true
				info.DoublePage = &b
			case "false", "0":
				b := false
				info.DoublePage = &b
			}
		case "ImageSize":
			if v, err := strconv.ParseInt(val, 10, 64); err == nil {
				info.ImageSize = &v
			}
		case "Key":
			info.Key = val
		case "Bookmark":
			info.Bookmark = val
		case "ImageWidth":
			if v, err := strconv.Atoi(val); err == nil {
				info.ImageWidth = &v
			}
		case "ImageHeight":
			if v, err := strconv.Atoi(val); err == nil {
				info.ImageHeight = &v
			}
		}
	}
	return info, hasImage
}
