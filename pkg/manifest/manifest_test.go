package manifest

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManifestUnmarshalMinimalJSON(t *testing.T) {
	var m Manifest
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [],
		"readingOrder": []
	}`), &m))

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links:        LinkList{},
		ReadingOrder: LinkList{},
	}, m, "unmarshalled JSON object should be equal to Manifest object")
}

func TestManifestUnmarshalFullJSON(t *testing.T) {
	var m Manifest
	require.NoError(t, json.Unmarshal([]byte(`{
		"@context": "https://readium.org/webpub-manifest/context.jsonld",
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"}
		],
		"resources": [
			{"href": "image.png", "type": "image/png"}
		],
		"toc": [
			{"href": "cover.html"},
			{"href": "chap1.html"}
		],
		"sub": {
			"links": [
				{"href": "sublink"}
			]
		}
	}`), &m))

	assert.Equal(t, Manifest{
		Context: []string{"https://readium.org/webpub-manifest/context.jsonld"},
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString("chap1.html", false), MediaType: &mediatype.HTML},
		},
		Resources: LinkList{
			Link{Href: MustNewHREFFromString("image.png", false), MediaType: &mediatype.PNG},
		},
		TableOfContents: LinkList{
			Link{Href: MustNewHREFFromString("cover.html", false)},
			Link{Href: MustNewHREFFromString("chap1.html", false)},
		},
		Subcollections: PublicationCollectionMap{
			"sub": {{
				Metadata: map[string]any{},
				Links:    []Link{{Href: MustNewHREFFromString("sublink", false)}},
			}},
		},
	}, m, "unmarshalled JSON object should be equal to Manifest object")
}

func TestManifestUnmarshalJSONContextAsArray(t *testing.T) {
	var m Manifest
	require.NoError(t, json.Unmarshal([]byte(`{
		"@context": ["context1", "context2"],
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"}
		]
	}`), &m))

	assert.Equal(t, Manifest{
		Context: []string{"context1", "context2"},
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString("chap1.html", false), MediaType: &mediatype.HTML},
		},
	}, m, "unmarshalled JSON object should be equal to Manifest object with @context array")
}

func TestManifestUnmarshalJSONRequiresMetadata(t *testing.T) {
	var m Manifest
	assert.Error(t, json.Unmarshal([]byte(`{
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"}
		]
	}`), &m))
}

func TestManifestFromJSONRejectsNull(t *testing.T) {
	// A null manifest was returned as nil without error, which callers
	// dereferenced.
	m, err := ManifestFromJSON(nil, true)
	assert.Nil(t, m)
	assert.Error(t, err)

	// JSON null leaves the manifest as it is, as encoding/json does.
	var manifest Manifest
	require.NoError(t, json.Unmarshal([]byte("null"), &manifest))
	var holder struct{ Manifest Manifest }
	require.NoError(t, json.Unmarshal([]byte(`{"Manifest": null}`), &holder))
}

// {readingOrder} used to be {spine}, so we parse {spine} as a fallback.
func TestManifestUnmarshalJSONSpinFallback(t *testing.T) {
	var m Manifest
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"spine": [
			{"href": "chap1.html", "type": "text/html"}
		]
	}`), &m))

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString("chap1.html", false), MediaType: &mediatype.HTML},
		},
	}, m)
}

/*func TestManifestUnmarshalJSONIgnoresMissingReadingOrderType(t *testing.T) {
	var m Manifest
	assert.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"},
			{"href": "chap2.html"}
		]
	}`), &m))

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString( "manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString( "chap1.html", false), MediaType: &mediatype.HTML},
		},
	}, m)
}

func TestManifestUnmarshalJSONIgnoresResourceWithoutType(t *testing.T) {
	var m Manifest
	assert.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"}
		],
		"resources": [
			{"href": "withtype", "type": "text/html"},
			{"href": "withouttype"}
		]
	}`), &m))

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString( "manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString( "chap1.html", false), MediaType: &mediatype.HTML},
		},
		Resources: LinkList{
			Link{Href: MustNewHREFFromString( "withtype", false), MediaType: &mediatype.HTML},
		},
	}, m)
}*/

func TestManifestMinimalJSON(t *testing.T) {
	bin, err := json.Marshal(Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links:        LinkList{},
		ReadingOrder: LinkList{},
	})
	require.NoError(t, err)

	assert.JSONEq(t, `{
		"@context": "https://readium.org/webpub-manifest/context.jsonld",
		"metadata": {"title": "Title"},
		"readingOrder": []
	}`, string(bin))
}

func TestManifestFullJSON(t *testing.T) {
	bin, err := json.Marshal(Manifest{
		Context: []string{"https://readium.org/webpub-manifest/context.jsonld"},
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{
			Link{Href: MustNewHREFFromString("chap1.html", false), MediaType: &mediatype.HTML},
		},
		Resources: LinkList{
			Link{Href: MustNewHREFFromString("image.png", false), MediaType: &mediatype.PNG},
		},
		TableOfContents: LinkList{
			Link{Href: MustNewHREFFromString("cover.html", false)}, Link{Href: MustNewHREFFromString("chap1.html", false)},
		},
		Subcollections: PublicationCollectionMap{
			"sub": {{
				Metadata: map[string]any{},
				Links:    []Link{{Href: MustNewHREFFromString("sublink", false)}},
			}},
		},
	})
	require.NoError(t, err)

	assert.JSONEq(t, `{
		"@context": "https://readium.org/webpub-manifest/context.jsonld",
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": "self"}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html"}
		],
		"resources": [
			{"href": "image.png", "type": "image/png"}
		],
		"toc": [
			{"href": "cover.html"},
			{"href": "chap1.html"}
		],
		"sub": {
			"metadata": {},
			"links": [
				{"href": "sublink"}
			]
		}
	}`, string(bin))
}

func TestManifestSelfLinkReplacedWhenPackaged(t *testing.T) {
	var rm map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": ["self"], "templated": false}
		],
		"readingOrder": []
	}`), &rm))
	m, err := ManifestFromJSON(rm, true)
	require.NoError(t, err)

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"alternate"}},
		},
		ReadingOrder: LinkList{},
	}, *m)
}

func TestManifestSelfLinkKeptWhenRemote(t *testing.T) {
	var rm map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "manifest.json", "rel": ["self"], "templated": false}
		],
		"readingOrder": []
	}`), &rm))
	m, err := ManifestFromJSON(rm, false)
	require.NoError(t, err)

	assert.Equal(t, Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString("Title"),
		},
		Links: LinkList{
			Link{Href: MustNewHREFFromString("manifest.json", false), Rels: Strings{"self"}},
		},
		ReadingOrder: LinkList{},
	}, *m)
}

func TestManifestHrefResolvedToRoot(t *testing.T) {
	var rm map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "http://example.com/manifest.json", "rel": ["self"], "templated": false}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html", "templated": false}
		]
	}`), &rm))

	m, err := ManifestFromJSON(rm, true)
	require.NoError(t, err)
	m2 := m.NormalizeHREFsToSelf()

	assert.Equal(t, "chap1.html", m2.ReadingOrder[0].Href.String())
}

func TestManifestHrefResolvedToRootRemotePackage(t *testing.T) {
	var rm map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{
		"metadata": {"title": "Title"},
		"links": [
			{"href": "http://example.com/directory/manifest.json", "rel": ["self"], "templated": false}
		],
		"readingOrder": [
			{"href": "chap1.html", "type": "text/html", "templated": false}
		]
	}`), &rm))

	m, err := ManifestFromJSON(rm, false)
	require.NoError(t, err)
	m2 := m.NormalizeHREFsToSelf()

	assert.Equal(t, "http://example.com/directory/chap1.html", m2.ReadingOrder[0].Href.String())
}

func TestManifestLocatorFromMinimalLink(t *testing.T) {
	manifest := Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString(""),
		},
		ReadingOrder: LinkList{{
			Href:      MustNewHREFFromString("href", false),
			MediaType: &mediatype.HTML,
			Title:     "Resource",
		}},
	}

	var z float64
	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href"),
		MediaType: mediatype.HTML,
		Title:     "Resource",
		Locations: Locations{
			Progression: &z,
		},
	}, manifest.LocatorFromLink(Link{
		Href: MustNewHREFFromString("href", false),
	}))
}

func TestManifestLocatorFromInside(t *testing.T) {
	manifest := Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString(""),
		},
		ReadingOrder: LinkList{{
			Href:      MustNewHREFFromString("href1", false),
			MediaType: &mediatype.HTML,
		}},
		Resources: LinkList{{
			Href:      MustNewHREFFromString("href2", false),
			MediaType: &mediatype.HTML,
		}},
		Links: LinkList{{
			Href:      MustNewHREFFromString("href3", false),
			MediaType: &mediatype.HTML,
		}},
	}

	var z float64
	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href1"),
		MediaType: mediatype.HTML,
		Locations: Locations{
			Progression: &z,
		},
	}, manifest.LocatorFromLink(Link{
		Href: MustNewHREFFromString("href1", false),
	}))
	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href2"),
		MediaType: mediatype.HTML,
		Locations: Locations{
			Progression: &z,
		},
	}, manifest.LocatorFromLink(Link{
		Href: MustNewHREFFromString("href2", false),
	}))
	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href3"),
		MediaType: mediatype.HTML,
		Locations: Locations{
			Progression: &z,
		},
	}, manifest.LocatorFromLink(Link{
		Href: MustNewHREFFromString("href3", false),
	}))
}

func TestManifestLocatorFromFullLinkWithFragment(t *testing.T) {
	manifest := Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString(""),
		},
		ReadingOrder: LinkList{{
			Href:      MustNewHREFFromString("href", false),
			MediaType: &mediatype.HTML,
			Title:     "Resource",
		}},
	}

	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href"),
		MediaType: mediatype.HTML,
		Title:     "Resource",
		Locations: Locations{
			Fragments: []string{"page=42"},
		},
	}, manifest.LocatorFromLink(Link{
		Href:      MustNewHREFFromString("href#page=42", false),
		MediaType: &mediatype.XML,
		Title:     "My link",
	}))
}

func TestManifestLocatorFallbackTitle(t *testing.T) {
	manifest := Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString(""),
		},
		ReadingOrder: LinkList{{
			Href:      MustNewHREFFromString("href", false),
			MediaType: &mediatype.HTML,
		}},
	}
	assert.Equal(t, &Locator{
		Href:      url.MustURLFromString("href"),
		MediaType: mediatype.HTML,
		Title:     "My link",
		Locations: Locations{
			Fragments: []string{"page=42"},
		},
	}, manifest.LocatorFromLink(Link{
		Href:      MustNewHREFFromString("href#page=42", false),
		MediaType: &mediatype.HTML,
		Title:     "My link",
	}))
}

func TestManifestLocatorLinkNotFound(t *testing.T) {
	manifest := Manifest{
		Metadata: Metadata{
			LocalizedTitle: NewLocalizedStringFromString(""),
		},
		ReadingOrder: LinkList{{
			Href:      MustNewHREFFromString("href", false),
			MediaType: &mediatype.HTML,
		}},
	}
	assert.Nil(t, manifest.LocatorFromLink(Link{
		Href: MustNewHREFFromString("notfound", false),
	}))
}

func TestLinksFromJSONArrayRoomAndSingleParse(t *testing.T) {
	nulls := make([]any, 10_000)
	ll, err := LinksFromJSONArray(nulls)
	require.NoError(t, err)
	assert.Empty(t, ll)
	assert.Equal(t, 0, cap(ll))

	// Missing metadata must return an error
	_, err = ManifestFromJSON(map[string]any{
		"readingOrder": []any{map[string]any{"href": "c1.xhtml", "type": "application/xhtml+xml"}},
	}, false)
	require.Error(t, err)
}

func TestManifestRefusesReadingOrderElementsThatAreNotObjects(t *testing.T) {
	for _, field := range []string{"readingOrder", "spine", "resources"} {
		raw := map[string]any{
			"metadata":     map[string]any{"title": "Book"},
			"readingOrder": []any{map[string]any{"href": "p1.png", "type": "image/png"}},
		}
		if field == "spine" {
			delete(raw, "readingOrder")
		}
		raw[field] = []any{"p1.png"}
		_, err := ManifestFromJSON(raw, false)
		require.Error(t, err, field)
		assert.Contains(t, err.Error(), "not a JSON object")
	}
}

func TestManifestOmitsUntypedReadingOrderAndResources(t *testing.T) {
	var m Manifest
	err := json.Unmarshal([]byte(`{
		"metadata": {"title": "Book"},
		"readingOrder": [
			{"href": "typed.png", "type": "image/png"},
			{"href": "untyped1.png"},
			{"href": "untyped2.png", "type": ""}
		],
		"resources": [
			{"href": "style.css", "type": "text/css"},
			{"href": "unknown.bin"}
		]
	}`), &m)
	require.NoError(t, err)
	require.Len(t, m.ReadingOrder, 1)
	assert.Equal(t, "typed.png", m.ReadingOrder[0].Href.String())
	require.Len(t, m.Resources, 1)
	assert.Equal(t, "style.css", m.Resources[0].Href.String())
}

func TestUnmarshalJSONNullLeavesValueAsIs(t *testing.T) {
	link := Link{Title: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &link))
	assert.Equal(t, "keep", link.Title)

	meta := Metadata{Identifier: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &meta))
	assert.Equal(t, "keep", meta.Identifier)

	contrib := Contributor{Identifier: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &contrib))
	assert.Equal(t, "keep", contrib.Identifier)

	subj := Subject{Code: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &subj))
	assert.Equal(t, "keep", subj.Code)

	alt := AltIdentifier{Value: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &alt))
	assert.Equal(t, "keep", alt.Value)

	tdm := TDM{Policy: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &tdm))
	assert.Equal(t, "keep", tdm.Policy)
	require.NoError(t, json.Unmarshal([]byte("{}"), &tdm))
	assert.Equal(t, "keep", tdm.Policy)

	a11y := A11y{Summary: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &a11y))
	assert.Equal(t, "keep", a11y.Summary)

	enc := Encryption{Algorithm: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &enc))
	assert.Equal(t, "keep", enc.Algorithm)

	ls := NewLocalizedStringFromString("keep")
	require.NoError(t, json.Unmarshal([]byte("null"), &ls))
	assert.Equal(t, "keep", ls.String())

	pc := PublicationCollection{Links: LinkList{{Title: "keep"}}}
	require.NoError(t, json.Unmarshal([]byte("null"), &pc))
	require.Len(t, pc.Links, 1)

	locs := Locations{Fragments: []string{"keep"}}
	require.NoError(t, json.Unmarshal([]byte("null"), &locs))
	assert.Equal(t, []string{"keep"}, locs.Fragments)

	loc := Locator{Title: "keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &loc))
	assert.Equal(t, "keep", loc.Title)

	strs := Strings{"keep"}
	require.NoError(t, json.Unmarshal([]byte("null"), &strs))
	assert.Equal(t, Strings{"keep"}, strs)
}

func TestMetadataListsRoomAndLinearSetDedup(t *testing.T) {
	nulls := make([]any, 5_000)
	c, err := ContributorFromJSONArray(nulls)
	require.NoError(t, err)
	assert.Equal(t, 0, cap(c))

	s, err := SubjectFromJSONArray(nulls)
	require.NoError(t, err)
	assert.Equal(t, 0, cap(s))

	a, err := AltIdentifierFromJSONArray(nulls)
	require.NoError(t, err)
	assert.Equal(t, 0, cap(a))

	repeats := make([]any, 1_000)
	for i := range repeats {
		repeats[i] = "cover"
	}
	deduped, err := parseSliceOrString(repeats, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"cover"}, deduped)
	assert.LessOrEqual(t, cap(deduped), setSearchLimit)

	distinct := make([]any, 40)
	want := make([]string, 40)
	for i := range distinct {
		v := string(rune('a'+i/26)) + string(rune('a'+i%26))
		distinct[i] = v
		want[i] = v
	}
	distinct = append(distinct, "aa", "ab")
	deduped, err = parseSliceOrString(distinct, true)
	require.NoError(t, err)
	assert.Equal(t, want, deduped)
}

func TestWholeNumbersAndLengths(t *testing.T) {
	var link Link
	require.NoError(t, json.Unmarshal([]byte(`{"href":"a","width":1e300,"height":0.5,"size":1024}`), &link))
	assert.Equal(t, uint(0), link.Width)
	assert.Equal(t, uint(0), link.Height)
	assert.Equal(t, uint(1024), link.Size)

	meta, err := MetadataFromJSON(map[string]any{
		"title":         "Book",
		"numberOfPages": float64(2.5),
	})
	require.NoError(t, err)
	assert.Nil(t, meta.NumberOfPages)

	metaZero, err := MetadataFromJSON(map[string]any{
		"title":         "Book",
		"numberOfPages": float64(0),
	})
	require.NoError(t, err)
	require.NotNil(t, metaZero.NumberOfPages)
	assert.Equal(t, uint(0), *metaZero.NumberOfPages)

	enc := Properties{"encrypted": map[string]any{
		"algorithm":       "http://www.w3.org/2001/04/xmlenc#aes256-cbc",
		"originalLength":  float64(-1),
		"original-length": float64(7),
	}}.Encryption()
	require.NotNil(t, enc)
	assert.Equal(t, int64(7), enc.OriginalLength)

	assert.Equal(t, int64(0), parseOptLength(math.NaN()))
	assert.Equal(t, int64(0), parseOptLength(math.Inf(1)))
	assert.Equal(t, int64(0), parseOptLength(uint64(math.MaxUint64)))
}

func TestMetadataDatesAndRFC3339(t *testing.T) {
	meta, err := MetadataFromJSON(map[string]any{
		"title":     "Book",
		"published": "2008-10-12",
		"modified":  "not a date",
	})
	require.NoError(t, err)
	require.NotNil(t, meta.Published)
	assert.Equal(t, time.Date(2008, 10, 12, 0, 0, 0, 0, time.UTC), meta.Published.UTC())
	assert.Nil(t, meta.Modified)

	// Lowercase t/z and leap second :60
	metaLeap, err := MetadataFromJSON(map[string]any{
		"title":     "Book",
		"published": "2016-12-31t23:59:60z",
	})
	require.NoError(t, err)
	require.NotNil(t, metaLeap.Published)
	assert.Equal(t, time.Date(2016, 12, 31, 23, 59, 59, 0, time.UTC), metaLeap.Published.UTC())
}

func TestPropertiesContainsAndEncryption(t *testing.T) {
	var link Link
	require.NoError(t, json.Unmarshal([]byte(`{
		"href": "c.xhtml",
		"properties": {
			"contains": ["mathml", "svg", "mathml"],
			"encrypted": {"scheme": "http://readium.org/2014/01/lcp"}
		}
	}`), &link))
	assert.Equal(t, []string{"mathml", "svg"}, link.Properties.Contains())

	enc := link.Properties.Encryption()
	require.NotNil(t, enc)
	assert.Equal(t, "http://readium.org/2014/01/lcp", enc.Scheme)
	assert.Equal(t, "", enc.Algorithm)

	_, err := EncryptionFromJSON(map[string]any{"scheme": "http://readium.org/2014/01/lcp"})
	require.Error(t, err)
}

func TestHREFEmptyTemplatedAndSafeResolve(t *testing.T) {
	h, err := NewHREFFromString("", true)
	require.NoError(t, err)
	assert.False(t, h.IsTemplated())
	require.NotNil(t, h.Resolve(nil, nil))

	m := Manifest{
		ReadingOrder: LinkList{
			{Href: h},
			{Href: MustNewHREFFromString("c1.xhtml", false)},
		},
	}
	found := m.LinkWithHref(url.MustURLFromString("c1.xhtml"))
	require.NotNil(t, found)
	assert.Equal(t, "c1.xhtml", found.Href.String())

	// Invalid expansion falls back to parameterless template instead of panicking
	bad := MustNewHREFFromString("http://h:{port}/a", true)
	resolved := bad.Resolve(nil, map[string]string{"port": "abc"})
	require.NotNil(t, resolved)
	assert.Equal(t, "http://h:/a", resolved.String())

	// Oversized expansion falls back safely
	huge := MustNewHREFFromString("search"+strings.Repeat("{q}", 65536), true)
	resHuge := huge.Resolve(nil, map[string]string{"q": strings.Repeat("\x01", 200)})
	require.NotNil(t, resHuge)
	assert.Equal(t, "search", resHuge.String())
}
