package epub

import (
	"context"
	"testing"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/guidednavigation"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadSmil(ctx context.Context, name string) (*guidednavigation.GuidedNavigationDocument, error) {
	n, rerr := fetcher.ReadResourceAsXML(ctx, fetcher.NewFileResource(manifest.Link{}, "./testdata/smil/"+name+".smil"))
	if rerr != nil {
		return nil, rerr.Cause
	}

	return ParseSMILDocument(n, url.MustURLFromString("OEBPS/page1.smil"))
}

func TestSMILDocTypicalAudio(t *testing.T) {
	doc, err := loadSmil(t.Context(), "audio1")
	require.NoError(t, err)
	assert.Empty(t, doc.Links)
	if assert.Len(t, doc.Guided, 6) {
		assert.Equal(t, "OEBPS/page1.xhtml#word0", doc.Guided[0].TextRef.String())
		assert.Equal(t, "OEBPS/audio/page1.m4a#t=0,0.84", doc.Guided[0].AudioRef.String())
	}
}

func TestSMILW3Examples(t *testing.T) {
	// Examples from the EPUB Media Overlay spec from W3
	for _, v := range []string{"w3-2", "w3-3", "w3-4", "w3-8", "w3-10"} {
		_, err := loadSmil(t.Context(), v)
		assert.NoError(t, err)
	}
}

func smilTextRefs(objects []guidednavigation.GuidedNavigationObject) []string {
	refs := make([]string, len(objects))
	for i, object := range objects {
		refs[i] = object.TextRef.String()
	}
	return refs
}

func TestSMILDocumentOrder(t *testing.T) {
	t.Run("table between paragraphs in body", func(t *testing.T) {
		doc, err := loadSmil(t.Context(), "w3-10")
		require.NoError(t, err)
		assert.Equal(t, []string{
			"OEBPS/c01.xhtml#para1", "OEBPS/c01.xhtml#t1", "OEBPS/c01.xhtml#para2",
		}, smilTextRefs(doc.Guided))
	})

	t.Run("figure between sentences in sequence", func(t *testing.T) {
		doc, err := loadSmil(t.Context(), "w3-3")
		require.NoError(t, err)
		require.Len(t, doc.Guided, 1)
		assert.Equal(t, []string{
			"OEBPS/chapter1.xhtml#section1_title",
			"OEBPS/chapter1.xhtml#text1",
			"OEBPS/chapter1.xhtml#text2",
			"OEBPS/chapter1.xhtml#figure",
			"OEBPS/chapter1.xhtml#text3",
			"OEBPS/chapter1.xhtml#text4",
		}, smilTextRefs(doc.Guided[0].Children))
	})
}

func TestSMILClipBoundaries(t *testing.T) {
	doc, err := loadSmil(t.Context(), "audio-clip")
	require.NoError(t, err)
	require.Len(t, doc.Guided, 3)
	assert.Equal(t, "OEBPS/audio/page1.m4a#t=,0.84", doc.Guided[0].AudioRef.String())
	assert.Equal(t, "OEBPS/audio/page1.m4a#t=0.84", doc.Guided[1].AudioRef.String())
	assert.Equal(t, "OEBPS/audio/page1.m4a", doc.Guided[2].AudioRef.String())
}
