package image

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseComicInfoFull(t *testing.T) {
	xmlData := []byte("\xef\xbb\xbf" + `<?xml version="1.0" encoding="utf-8"?>
<ComicInfo xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <Title>The Adventure Begins</Title>
  <Series>Space Rangers</Series>
  <Number>1.5</Number>
  <Count>12</Count>
  <Volume>2</Volume>
  <AlternateSeries>Galactic Crossover</AlternateSeries>
  <AlternateNumber>4</AlternateNumber>
  <AlternateCount>6</AlternateCount>
  <Summary>An epic journey across the nebula.</Summary>
  <Notes>Digitally remastered edition</Notes>
  <Year>2025</Year>
  <Month>7</Month>
  <Day>19</Day>
  <Writer>Alice Writer, Bob Co-Writer, </Writer>
  <Penciller>Carol Pencil</Penciller>
  <Inker>Dan Ink, Eve Ink</Inker>
  <Colorist>Frank Color</Colorist>
  <Letterer>Grace Letters</Letterer>
  <CoverArtist>Heidi Cover, Ivan Cover</CoverArtist>
  <Editor>Judy Editor</Editor>
  <Translator>Ken Translator</Translator>
  <Publisher>Anansi Press</Publisher>
  <Imprint>Anansi Imprint</Imprint>
  <Genre>Science-Fiction, Action, Adventure</Genre>
  <Tags>space, mecha</Tags>
  <Web>https://example.com/comic</Web>
  <PageCount>4</PageCount>
  <LanguageISO>ja</LanguageISO>
  <Format>Trade Paperback</Format>
  <BlackAndWhite>Yes</BlackAndWhite>
  <Manga>YesAndRightToLeft</Manga>
  <Characters>Nova, Orion</Characters>
  <Teams>Star Corps</Teams>
  <Locations>Andromeda</Locations>
  <ScanInformation>Scanner 1</ScanInformation>
  <StoryArc>Nebula War</StoryArc>
  <StoryArcNumber>2</StoryArcNumber>
  <SeriesGroup>Cosmic Universe</SeriesGroup>
  <AgeRating>Teen</AgeRating>
  <CommunityRating>4.5</CommunityRating>
  <MainCharacterOrTeam>Nova</MainCharacterOrTeam>
  <Review>Great start!</Review>
  <GTIN>978-3-16-148410-0</GTIN>
  <Pages>
    <Page Image="0" Type="FrontCover" ImageSize="12345" ImageWidth="800" ImageHeight="1200" Key="k0" Bookmark="Cover" />
    <Page Image="1" Type="InnerCover" DoublePage="false" />
    <Page Image="2" Type="Story" DoublePage="true" ImageWidth="1600" ImageHeight="1200" Bookmark="Chapter 1" />
    <Page Image="3" Type="BackCover" DoublePage="0" />
    <Page Type="Other" />
  </Pages>
</ComicInfo>`)

	ci, err := ParseComicInfo(xmlData)
	require.NoError(t, err)
	require.NotNil(t, ci)

	assert.Equal(t, "The Adventure Begins", ci.Title)
	assert.Equal(t, "Space Rangers", ci.Series)
	assert.Equal(t, "1.5", ci.Number)
	assert.Equal(t, "Galactic Crossover", ci.AlternateSeries)
	assert.Equal(t, "4", ci.AlternateNumber)
	assert.Equal(t, "An epic journey across the nebula.", ci.Summary)
	assert.Equal(t, "Anansi Press", ci.Publisher)
	assert.Equal(t, "Anansi Imprint", ci.Imprint)
	assert.Equal(t, "ja", ci.LanguageISO)
	assert.Equal(t, "978-3-16-148410-0", ci.GTIN)
	assert.Equal(t, "Teen", ci.AgeRating)
	assert.Equal(t, []string{"https://example.com/comic"}, ci.Web)
	assert.Equal(t, []string{"space", "mecha"}, ci.Tags)
	assert.Equal(t, MangaYesAndRightToLeft, ci.Manga)
	assert.Equal(t, []string{"Alice Writer", "Bob Co-Writer"}, ci.Writers)
	assert.Equal(t, []string{"Carol Pencil"}, ci.Pencillers)
	assert.Equal(t, []string{"Dan Ink", "Eve Ink"}, ci.Inkers)
	assert.Equal(t, []string{"Frank Color"}, ci.Colorists)
	assert.Equal(t, []string{"Grace Letters"}, ci.Letterers)
	assert.Equal(t, []string{"Heidi Cover", "Ivan Cover"}, ci.CoverArtists)
	assert.Equal(t, []string{"Judy Editor"}, ci.Editors)
	assert.Equal(t, []string{"Ken Translator"}, ci.Translators)
	assert.Equal(t, []string{"Science-Fiction", "Action", "Adventure"}, ci.Genres)
	require.Len(t, ci.Pages, 4, "page without Image attribute should be skipped")
	assert.Equal(t, PageTypeFrontCover, ci.Pages[0].Type)
	assert.Equal(t, "k0", ci.Pages[0].Key)
	assert.Equal(t, "Cover", ci.Pages[0].Bookmark)
	require.NotNil(t, ci.Pages[2].DoublePage)
	assert.True(t, *ci.Pages[2].DoublePage)

	m := ci.ToMetadata()
	assert.Equal(t, SchemaTypeComicIssue, m.Type)
	assert.Equal(t, "978-3-16-148410-0", m.Identifier)
	assert.Equal(t, "The Adventure Begins", m.Title())
	assert.Equal(t, "An epic journey across the nebula.", m.Description)
	require.NotNil(t, m.Published)
	assert.Equal(t, time.Date(2025, 7, 19, 0, 0, 0, 0, time.UTC), *m.Published)
	assert.Equal(t, manifest.Strings{"ja"}, m.Languages)
	assert.Equal(t, manifest.RTL, m.ReadingProgression)

	// Subjects
	require.Len(t, m.Subjects, 3)
	assert.Equal(t, "Science-Fiction", m.Subjects[0].Name())
	assert.Equal(t, "Action", m.Subjects[1].Name())
	assert.Equal(t, "Adventure", m.Subjects[2].Name())

	// Contributors
	require.Len(t, m.Authors, 2)
	assert.Equal(t, "Alice Writer", m.Authors[0].Name())
	assert.Equal(t, "Bob Co-Writer", m.Authors[1].Name())
	require.Len(t, m.Pencilers, 1)
	assert.Equal(t, "Carol Pencil", m.Pencilers[0].Name())
	require.Len(t, m.Inkers, 2)
	require.Len(t, m.Colorists, 1)
	require.Len(t, m.Letterers, 1)
	require.Len(t, m.Editors, 1)
	require.Len(t, m.Translators, 1)
	require.Len(t, m.Publishers, 1)
	assert.Equal(t, "Anansi Press", m.Publishers[0].Name())
	require.Len(t, m.Imprints, 1)
	assert.Equal(t, "Anansi Imprint", m.Imprints[0].Name())

	// CoverArtists map to Contributors with MARC role "cov"
	require.Len(t, m.Contributors, 2)
	assert.Equal(t, "Heidi Cover", m.Contributors[0].Name())
	assert.Equal(t, manifest.Strings{"cov"}, m.Contributors[0].Roles)
	assert.Equal(t, "Ivan Cover", m.Contributors[1].Name())
	assert.Equal(t, manifest.Strings{"cov"}, m.Contributors[1].Roles)

	// BelongsTo series
	series := m.BelongsToSeries()
	require.Len(t, series, 2)
	assert.Equal(t, "Space Rangers", series[0].Name())
	require.NotNil(t, series[0].Position)
	assert.InDelta(t, 1.5, *series[0].Position, 1e-9)
	assert.Equal(t, "Galactic Crossover", series[1].Name())
	require.NotNil(t, series[1].Position)
	assert.InDelta(t, 4.0, *series[1].Position, 1e-9)

	// Schema.org properties valid on https://schema.org/ComicIssue
	assert.Equal(t, "1.5", m.OtherMetadata["schema:issueNumber"])
	assert.Equal(t, "Teen", m.OtherMetadata["schema:contentRating"])
	assert.Equal(t, "https://example.com/comic", m.OtherMetadata["schema:sameAs"])
	assert.Equal(t, []string{"space", "mecha"}, m.OtherMetadata["schema:keywords"])

	// Unmapped fields use Anansi documentation URI prefix with lowercased tag names
	assert.Equal(t, "2", m.OtherMetadata[ComicInfoMetadataPrefix+"volume"])
	assert.Equal(t, "12", m.OtherMetadata[ComicInfoMetadataPrefix+"count"])
	assert.Equal(t, "4.5", m.OtherMetadata[ComicInfoMetadataPrefix+"communityrating"])
	assert.Equal(t, []string{"Nova", "Orion"}, m.OtherMetadata[ComicInfoMetadataPrefix+"characters"])
	assert.Equal(t, "Star Corps", m.OtherMetadata[ComicInfoMetadataPrefix+"teams"])
	assert.Equal(t, "Andromeda", m.OtherMetadata[ComicInfoMetadataPrefix+"locations"])
	assert.Equal(t, "Nebula War", m.OtherMetadata[ComicInfoMetadataPrefix+"storyarc"])
	assert.Equal(t, "2", m.OtherMetadata[ComicInfoMetadataPrefix+"storyarcnumber"])
	assert.Equal(t, "Cosmic Universe", m.OtherMetadata[ComicInfoMetadataPrefix+"seriesgroup"])
	assert.Equal(t, "Great start!", m.OtherMetadata[ComicInfoMetadataPrefix+"review"])
	assert.NotContains(t, m.OtherMetadata, ComicInfoMetadataPrefix+"agerating")
	assert.NotContains(t, m.OtherMetadata, ComicInfoMetadataPrefix+"tags")
	assert.NotContains(t, m.OtherMetadata, ComicInfoMetadataPrefix+"web")

	// Verify JSON round-trip preserves @type and schema:* extensions.
	encoded, err := json.Marshal(m)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(encoded, &raw))
	rt, err := manifest.MetadataFromJSON(raw)
	require.NoError(t, err)
	assert.Equal(t, SchemaTypeComicIssue, rt.Type)
	assert.Equal(t, "1.5", rt.OtherMetadata["schema:issueNumber"])
	assert.Equal(t, "Teen", rt.OtherMetadata["schema:contentRating"])
	assert.Equal(t, "https://example.com/comic", rt.OtherMetadata["schema:sameAs"])
	assert.Equal(t, []any{"space", "mecha"}, rt.OtherMetadata["schema:keywords"])
}

func TestParseComicInfoEdgeCases(t *testing.T) {
	t.Run("non-ComicInfo root fails", func(t *testing.T) {
		_, err := ParseComicInfo([]byte(`<OtherRoot><Title>Foo</Title></OtherRoot>`))
		assert.Error(t, err)
	})

	t.Run("malformed XML fails", func(t *testing.T) {
		_, err := ParseComicInfo([]byte(`<ComicInfo><Title>Broken`))
		assert.Error(t, err)
	})

	t.Run("ISO-8859-1 encoding supported", func(t *testing.T) {
		// "Café" in ISO-8859-1: C a f 0xe9
		raw := append([]byte(`<?xml version="1.0" encoding="iso-8859-1"?><ComicInfo><Title>Caf`), 0xe9)
		raw = append(raw, []byte(`</Title></ComicInfo>`)...)
		ci, err := ParseComicInfo(raw)
		require.NoError(t, err)
		assert.Equal(t, "Café", ci.Title)
	})

	t.Run("date defaults, partial dates, and invalid day", func(t *testing.T) {
		// ComicRack defaults (-1) must not set Published.
		ci, err := ParseComicInfo([]byte(`<ComicInfo><Year>-1</Year><Month>-1</Month><Day>-1</Day></ComicInfo>`))
		require.NoError(t, err)
		assert.Nil(t, ci.ToMetadata().Published)

		// Year only -> Jan 1
		ci, err = ParseComicInfo([]byte(`<ComicInfo><Year>2024</Year></ComicInfo>`))
		require.NoError(t, err)
		require.NotNil(t, ci.ToMetadata().Published)
		assert.Equal(t, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), *ci.ToMetadata().Published)

		// Invalid day (Feb 31) falls back cleanly to 1st of month without rolling to March.
		ci, err = ParseComicInfo([]byte(`<ComicInfo><Year>2024</Year><Month>2</Month><Day>31</Day></ComicInfo>`))
		require.NoError(t, err)
		require.NotNil(t, ci.ToMetadata().Published)
		assert.Equal(t, time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC), *ci.ToMetadata().Published)
	})

	t.Run("non-numeric series number preserves schema:issueNumber and leaves Position nil", func(t *testing.T) {
		ci, err := ParseComicInfo([]byte(`<ComicInfo>
			<Series>My Comic</Series>
			<Number>1.MU</Number>
			<AlternateSeries>Event</AlternateSeries>
			<AlternateNumber>Omega</AlternateNumber>
		</ComicInfo>`))
		require.NoError(t, err)
		m := ci.ToMetadata()
		assert.Equal(t, SchemaTypeComicIssue, m.Type)
		series := m.BelongsToSeries()
		require.Len(t, series, 2)
		assert.Equal(t, "My Comic", series[0].Name())
		assert.Nil(t, series[0].Position)
		assert.Equal(t, "Event", series[1].Name())
		assert.Nil(t, series[1].Position)
		assert.Equal(t, "1.MU", m.OtherMetadata["schema:issueNumber"])
		assert.Equal(t, "Omega", m.OtherMetadata[ComicInfoMetadataPrefix+"alternatenumber"])
	})

	t.Run("unicode vulgar fractions and signed numbers in Position", func(t *testing.T) {
		cases := []struct {
			input string
			want  *float64
		}{
			{"½", ptrFloat(0.5)},
			{"¼", ptrFloat(0.25)},
			{"¾", ptrFloat(0.75)},
			{"1½", ptrFloat(1.5)},
			{"1 ½", ptrFloat(1.5)},
			{"-½", ptrFloat(-0.5)},
			{"-1½", ptrFloat(-1.5)},
			{"-0½", ptrFloat(-0.5)},
			{".5", ptrFloat(0.5)},
			{"-1", ptrFloat(-1)},
			{" 11 ", ptrFloat(11)},
			{"∞", nil},
			{"NaN", nil},
			{"Inf", nil},
			{"abc½", nil},
			{"+-½", nil},
			{"50-X", nil},
		}
		for _, tc := range cases {
			got := parsePosition(tc.input)
			if tc.want == nil {
				assert.Nil(t, got, "input %q", tc.input)
			} else {
				require.NotNil(t, got, "input %q", tc.input)
				assert.InDelta(t, *tc.want, *got, 1e-9, "input %q", tc.input)
			}
		}
	})

	t.Run("deduplicates comma-separated contributors, genres, tags, and space-separated web URLs", func(t *testing.T) {
		ci, err := ParseComicInfo([]byte(`<ComicInfo>
			<Penciller>Alice, Bob, Alice, Carol, Bob</Penciller>
			<Genre>Action, Sci-Fi, Action</Genre>
			<Tags>robots</Tags>
			<Web>https://example.com/a https://example.com/b https://example.com/a</Web>
			<Characters>3-D Man (Garrett, Jr.), Hulk, Hulk</Characters>
			<Teams>Avengers, X-Men, Avengers</Teams>
			<Locations>Gotham City, Metropolis</Locations>
			<SeriesGroup>Batman, Justice League</SeriesGroup>
			<StoryArc>Arc A, Arc B</StoryArc>
			<StoryArcNumber>1, 1</StoryArcNumber>
		</ComicInfo>`))
		require.NoError(t, err)
		assert.Equal(t, []string{"Alice", "Bob", "Carol"}, ci.Pencillers)
		assert.Equal(t, []string{"Action", "Sci-Fi"}, ci.Genres)
		assert.Equal(t, []string{"robots"}, ci.Tags)
		assert.Equal(t, []string{"https://example.com/a", "https://example.com/b"}, ci.Web)

		m := ci.ToMetadata()
		require.Len(t, m.Pencilers, 3)
		assert.Equal(t, "Alice", m.Pencilers[0].Name())
		assert.Equal(t, "Bob", m.Pencilers[1].Name())
		assert.Equal(t, "Carol", m.Pencilers[2].Name())
		assert.Equal(t, "robots", m.OtherMetadata["schema:keywords"])
		assert.Equal(t, []string{"https://example.com/a", "https://example.com/b"}, m.OtherMetadata["schema:sameAs"])
		assert.Equal(t, []string{"3-D Man (Garrett, Jr.)", "Hulk"}, m.OtherMetadata[ComicInfoMetadataPrefix+"characters"])
		assert.Equal(t, []string{"Avengers", "X-Men"}, m.OtherMetadata[ComicInfoMetadataPrefix+"teams"])
		assert.Equal(t, []string{"Gotham City", "Metropolis"}, m.OtherMetadata[ComicInfoMetadataPrefix+"locations"])
		assert.Equal(t, []string{"Batman", "Justice League"}, m.OtherMetadata[ComicInfoMetadataPrefix+"seriesgroup"])
		assert.Equal(t, []string{"Arc A", "Arc B"}, m.OtherMetadata[ComicInfoMetadataPrefix+"storyarc"])
		// StoryArcNumber preserves duplicates so positional pairing with StoryArc stays intact.
		assert.Equal(t, []string{"1", "1"}, m.OtherMetadata[ComicInfoMetadataPrefix+"storyarcnumber"])
	})

	t.Run("canonicalizes LanguageISO per BCP 47 casing", func(t *testing.T) {
		cases := map[string]string{
			"EN":         "en",
			"en-us":      "en-US",
			"EN-US":      "en-US",
			"zh-hant-tw": "zh-Hant-TW",
			"sr-cyrl":    "sr-Cyrl",
			"es-419":     "es-419",
			"en-x-us":    "en-x-us",
		}
		for raw, want := range cases {
			ci, err := ParseComicInfo([]byte(`<ComicInfo><LanguageISO>` + raw + `</LanguageISO></ComicInfo>`))
			require.NoError(t, err)
			assert.Equal(t, want, ci.LanguageISO, "input %q", raw)
			assert.Equal(t, manifest.Strings{want}, ci.ToMetadata().Languages, "input %q", raw)
		}
	})

	t.Run("manga values and case-insensitive page types including list and delete alias", func(t *testing.T) {
		ci, err := ParseComicInfo([]byte(`<ComicInfo>
			<Manga>yes</Manga>
			<Pages>
				<Page Image="0" Type="frontcover story" DoublePage="1" />
				<Page Image="1" Type="delete" />
				<Page Image="2" Type="advertisement" />
				<Page Image="3" Type="roundup" />
				<Page Image="4" Type="editorial" />
				<Page Image="5" Type="letters" />
				<Page Image="6" Type="preview" />
				<Page Image="7" Type="other" />
			</Pages>
		</ComicInfo>`))
		require.NoError(t, err)
		assert.Equal(t, MangaYes, ci.Manga)
		assert.Equal(t, manifest.None, ci.ToMetadata().ReadingProgression)
		require.Len(t, ci.Pages, 8)
		assert.True(t, ci.Pages[0].HasType(PageTypeFrontCover))
		assert.True(t, ci.Pages[0].HasType(PageTypeStory))
		require.NotNil(t, ci.Pages[0].DoublePage)
		assert.True(t, *ci.Pages[0].DoublePage)
		assert.Equal(t, PageTypeDeleted, ci.Pages[1].Type)
		assert.Equal(t, PageTypeAdvertisement, ci.Pages[2].Type)
		assert.Equal(t, PageTypeRoundup, ci.Pages[3].Type)
		assert.Equal(t, PageTypeEditorial, ci.Pages[4].Type)
		assert.Equal(t, PageTypeLetters, ci.Pages[5].Type)
		assert.Equal(t, PageTypePreview, ci.Pages[6].Type)
		assert.Equal(t, PageTypeOther, ci.Pages[7].Type)
	})
}

func TestImageParserAppliesComicInfoCBZAndCBR(t *testing.T) {
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	imgBytes := pngBuf.Bytes()

	comicInfoXML := []byte(`<?xml version="1.0" encoding="utf-8"?>
<ComicInfo>
  <Title>Manga Volume 1</Title>
  <Series>Great Manga</Series>
  <Number>1</Number>
  <Writer>Sensei</Writer>
  <Manga>YesAndRightToLeft</Manga>
  <Pages>
    <Page Image="0" Type="Advertisement" />
    <Page Image="1" Type="FrontCover" ImageWidth="900" ImageHeight="1400" ImageSize="50000" Bookmark="Cover" />
    <Page Image="2" Type="Story" DoublePage="true" Bookmark="Chapter 1" />
    <Page Image="99" Type="BackCover" DoublePage="true" />
  </Pages>
</ComicInfo>`)

	t.Run("CBZ with ComicInfo.xml", func(t *testing.T) {
		cbzPath := filepath.Join(t.TempDir(), "manga.cbz")
		out, err := os.Create(cbzPath)
		require.NoError(t, err)
		zw := zip.NewWriter(out)
		for name, data := range map[string][]byte{
			"00.png":            imgBytes,
			"01.png":            imgBytes,
			"02.png":            imgBytes,
			"comicinfo.xml":     comicInfoXML,
			"sub/ComicInfo.xml": []byte(`<ComicInfo><Title>Nested Ignored</Title></ComicInfo>`),
		} {
			w, err := zw.Create(name)
			require.NoError(t, err)
			_, err = w.Write(data)
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		require.NoError(t, out.Close())

		u, err := url.FromFilepath(cbzPath)
		require.NoError(t, err)
		a := asset.File(u)
		fet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
			ArchiveFactory: archive.NewArchiveFactory(),
		}, "")
		require.NoError(t, err)
		defer fet.Close()

		b, err := NewParser().Parse(t.Context(), a, fet)
		require.NoError(t, err)
		require.NotNil(t, b)
		pub := b.Build()
		defer pub.Close()

		assert.Equal(t, "Manga Volume 1", pub.Manifest.Metadata.Title())
		assert.Equal(t, SchemaTypeComicIssue, pub.Manifest.Metadata.Type)
		assert.Equal(t, "1", pub.Manifest.Metadata.OtherMetadata["schema:issueNumber"])
		assert.Equal(t, manifest.RTL, pub.Manifest.Metadata.ReadingProgression)
		assert.Equal(t, manifest.LayoutFixed, pub.Manifest.Metadata.Layout)
		assert.Equal(t, manifest.Profiles{manifest.ProfileDivina}, pub.Manifest.Metadata.ConformsTo)
		require.Len(t, pub.Manifest.Metadata.Authors, 1)
		assert.Equal(t, "Sensei", pub.Manifest.Metadata.Authors[0].Name())

		require.Len(t, pub.Manifest.ReadingOrder, 3)
		// Page 0 has no cover rel because page 1 is explicitly declared FrontCover.
		assert.Empty(t, pub.Manifest.ReadingOrder[0].Rels)
		// Page 1 is cover with dimensions & size.
		assert.Equal(t, manifest.Strings{"cover"}, pub.Manifest.ReadingOrder[1].Rels)
		assert.Equal(t, uint(900), pub.Manifest.ReadingOrder[1].Width)
		assert.Equal(t, uint(1400), pub.Manifest.ReadingOrder[1].Height)
		assert.Equal(t, uint(50000), pub.Manifest.ReadingOrder[1].Size)
		// Page 2 is story start + double-page center spread.
		assert.Equal(t, manifest.Strings{"start"}, pub.Manifest.ReadingOrder[2].Rels)
		assert.Equal(t, manifest.PageCenter, pub.Manifest.ReadingOrder[2].Properties.Page())

		// Bookmarks populate TableOfContents.
		require.Len(t, pub.Manifest.TableOfContents, 2)
		assert.Equal(t, "Cover", pub.Manifest.TableOfContents[0].Title)
		assert.Equal(t, pub.Manifest.ReadingOrder[1].Href, pub.Manifest.TableOfContents[0].Href)
		assert.Equal(t, "Chapter 1", pub.Manifest.TableOfContents[1].Title)
		assert.Equal(t, pub.Manifest.ReadingOrder[2].Href, pub.Manifest.TableOfContents[1].Href)
	})

	t.Run("story on same page as FrontCover prefers cover rel only", func(t *testing.T) {
		cbzPath := filepath.Join(t.TempDir(), "single.cbz")
		out, err := os.Create(cbzPath)
		require.NoError(t, err)
		zw := zip.NewWriter(out)
		for name, data := range map[string][]byte{
			"01.png":        imgBytes,
			"ComicInfo.xml": []byte(`<ComicInfo><Pages><Page Image="0" Type="FrontCover Story"/></Pages></ComicInfo>`),
		} {
			w, err := zw.Create(name)
			require.NoError(t, err)
			_, err = w.Write(data)
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		require.NoError(t, out.Close())

		u, err := url.FromFilepath(cbzPath)
		require.NoError(t, err)
		a := asset.File(u)
		fet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
			ArchiveFactory: archive.NewArchiveFactory(),
		}, "")
		require.NoError(t, err)
		defer fet.Close()

		b, err := NewParser().Parse(t.Context(), a, fet)
		require.NoError(t, err)
		pub := b.Build()
		defer pub.Close()

		assert.Equal(t, manifest.Strings{"cover"}, pub.Manifest.ReadingOrder[0].Rels)
	})

	t.Run("malformed ComicInfo.xml falls back cleanly", func(t *testing.T) {
		cbzPath := filepath.Join(t.TempDir(), "broken_meta.cbz")
		out, err := os.Create(cbzPath)
		require.NoError(t, err)
		zw := zip.NewWriter(out)
		for name, data := range map[string][]byte{
			"01.png":        imgBytes,
			"ComicInfo.xml": []byte(`<ComicInfo><Title>Broken`),
		} {
			w, err := zw.Create(name)
			require.NoError(t, err)
			_, err = w.Write(data)
			require.NoError(t, err)
		}
		require.NoError(t, zw.Close())
		require.NoError(t, out.Close())

		u, err := url.FromFilepath(cbzPath)
		require.NoError(t, err)
		a := asset.File(u)
		fet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
			ArchiveFactory: archive.NewArchiveFactory(),
		}, "")
		require.NoError(t, err)
		defer fet.Close()

		b, err := NewParser().Parse(t.Context(), a, fet)
		require.NoError(t, err)
		pub := b.Build()
		defer pub.Close()

		assert.Equal(t, "broken_meta.cbz", pub.Manifest.Metadata.Title())
		assert.Equal(t, manifest.Strings{"cover"}, pub.Manifest.ReadingOrder[0].Rels)
	})

	t.Run("CBR (RAR5) with ComicInfo.xml", func(t *testing.T) {
		cbrBytes := buildTestRAR5ForComic(map[string][]byte{
			"01.png":        imgBytes,
			"02.png":        imgBytes,
			"ComicInfo.xml": []byte(`<ComicInfo><Title>RAR Comic</Title><Manga>YesAndRightToLeft</Manga><Pages><Page Image="1" Type="Story" DoublePage="true"/></Pages></ComicInfo>`),
		})
		cbrPath := filepath.Join(t.TempDir(), "issue.cbr")
		require.NoError(t, os.WriteFile(cbrPath, cbrBytes, 0o600))

		u, err := url.FromFilepath(cbrPath)
		require.NoError(t, err)
		a := asset.File(u)
		fet, err := a.CreateFetcher(t.Context(), asset.Dependencies{
			ArchiveFactory: archive.NewArchiveFactory(),
		}, "")
		require.NoError(t, err)
		defer fet.Close()

		b, err := NewParser().Parse(t.Context(), a, fet)
		require.NoError(t, err)
		require.NotNil(t, b)
		pub := b.Build()
		defer pub.Close()

		assert.Equal(t, "RAR Comic", pub.Manifest.Metadata.Title())
		assert.Equal(t, manifest.RTL, pub.Manifest.Metadata.ReadingProgression)
		require.Len(t, pub.Manifest.ReadingOrder, 2)
		assert.Equal(t, manifest.Strings{"cover"}, pub.Manifest.ReadingOrder[0].Rels)
		assert.Equal(t, manifest.Strings{"start"}, pub.Manifest.ReadingOrder[1].Rels)
		assert.Equal(t, manifest.PageCenter, pub.Manifest.ReadingOrder[1].Properties.Page())
	})
}

func ptrFloat(v float64) *float64 {
	return &v
}

func buildTestRAR5ForComic(entries map[string][]byte) []byte {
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
	out := append([]byte(nil), 0x52, 0x61, 0x72, 0x21, 0x1a, 0x07, 0x01, 0x00)
	out = append(out, frame(1, appendVarint(nil, 0), nil)...)
	for name, payload := range entries {
		var fdata []byte
		fdata = appendVarint(fdata, 0x0004) // file5HasCRC32
		fdata = appendVarint(fdata, uint64(len(payload)))
		fdata = appendVarint(fdata, 0o644)
		fdata = binary.LittleEndian.AppendUint32(fdata, crc32.ChecksumIEEE(payload))
		fdata = appendVarint(fdata, 0) // stored
		fdata = appendVarint(fdata, 1) // Unix
		fdata = appendVarint(fdata, uint64(len(name)))
		fdata = append(fdata, name...)
		out = append(out, frame(2, fdata, payload)...)
	}
	return append(out, frame(5, appendVarint(nil, 0), nil)...)
}
