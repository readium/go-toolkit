package audio

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMP4Box(typ string, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(payload)))
	return append(append(b, typ...), payload...)
}

// The fixture contains a silent AAC track encoded by FFmpeg. ExifTool wrote
// its iTunes item list, including the 7×5 AVIF cover.
func TestITunesAudiobook(t *testing.T) {
	publication := parseRichAudio(t, "testdata/itunes-tags.m4b").Build()
	defer publication.Close()
	m := publication.Manifest
	assert.Equal(t, "The Book", m.Metadata.Title())
	assert.Equal(t, "Book, The", m.Metadata.SortAs())
	assert.Equal(t, "A Journey", m.Metadata.Subtitle())
	assert.Equal(t, "Full book description", m.Metadata.Description)
	require.Len(t, m.ReadingOrder, 1)
	assert.Equal(t, "Opening", m.ReadingOrder[0].Title)
	require.Len(t, m.Metadata.Authors, 1)
	assert.Equal(t, "Writer", m.Metadata.Authors[0].Name())
	require.Len(t, m.Metadata.Narrators, 1)
	assert.Equal(t, "Reader", m.Metadata.Narrators[0].Name())
	require.Len(t, m.Metadata.Publishers, 1)
	assert.Equal(t, "Small Press", m.Metadata.Publishers[0].Name())
	assert.Equal(t, []manifest.AltIdentifier{{Scheme: "https://itunes.apple.com", Value: "123456789"}}, m.Metadata.AltIdentifiers)
	assert.Equal(t, []manifest.AltIdentifier{{Scheme: "https://itunes.apple.com", Value: "23456789"}}, m.Metadata.Authors[0].AltIdentifier)
	cover := m.Links.FirstWithRel("cover")
	require.NotNil(t, cover)
	assert.Equal(t, &mediatype.AVIF, cover.MediaType)
	assert.EqualValues(t, 7, cover.Width)
	assert.EqualValues(t, 5, cover.Height)
}

func TestITunesIDsBelongToNamedContributor(t *testing.T) {
	tags := &audioTags{Author: "Writer", Artist: "Performer", Composer: "Composer", ITunesArtistID: "123", ITunesComposerID: "456"}
	var m manifest.Metadata
	applyTagsToMetadata(&m, tags)
	require.Len(t, m.Authors, 1)
	assert.Equal(t, "Writer", m.Authors[0].Name())
	assert.Empty(t, m.Authors[0].AltIdentifier)
	tags.Author, tags.Artist = "", ""
	applyTagsToMetadata(&m, tags)
	assert.Equal(t, "Composer", m.Authors[0].Name())
	require.Len(t, m.Authors[0].AltIdentifier, 1)
	assert.Equal(t, "456", m.Authors[0].AltIdentifier[0].Value)

	// When Artist and Composer share the author's name and only cmID is set,
	// keep the composer ID rather than dropping it on the empty artist ID.
	tags = &audioTags{Artist: "Same", Composer: "Same", ITunesComposerID: "456"}
	m = manifest.Metadata{}
	applyTagsToMetadata(&m, tags)
	require.Len(t, m.Authors, 1)
	require.Len(t, m.Authors[0].AltIdentifier, 1)
	assert.Equal(t, "456", m.Authors[0].AltIdentifier[0].Value)
}

func TestDuplicateEmptyAndFreeformTags(t *testing.T) {
	textAtom := func(name, value string) []byte {
		b := append(binary.BigEndian.AppendUint32(nil, 1), 0, 0, 0, 0)
		return testMP4Box(name, testMP4Box("data", append(b, value...)))
	}
	freeform := func(domain, name, value string) []byte {
		b := testMP4Box("mean", append(make([]byte, 4), domain...))
		b = append(b, testMP4Box("name", append(make([]byte, 4), name...))...)
		data := append(binary.BigEndian.AppendUint32(nil, 1), 0, 0, 0, 0)
		b = append(b, testMP4Box("data", append(data, value...))...)
		return testMP4Box("----", b)
	}
	covr := testMP4Box("covr", testMP4Box("data", append(make([]byte, 8), 1, 2, 3)))
	var items []byte
	items = append(items, textAtom("\xa9aut", "Writer")...)
	items = append(items, textAtom("auth", "   ")...)
	items = append(items, covr...)
	items = append(items, freeform("com.apple.iTunes", "covr", "not-a-cover")...)
	items = append(items, freeform("com.apple.iTunes", "Subtitle", "Part One")...)
	payload := testMP4Box("meta", append(make([]byte, 4), testMP4Box("ilst", items)...))
	res, size := bytesResource(payload)
	tags := mp4Tags(mp4Box{ctx: t.Context(), res: res, end: size})
	require.NotNil(t, tags)
	assert.Equal(t, "Writer", tags.Author)
	assert.Equal(t, "Part One", tags.Subtitle)
	require.NotNil(t, tags.Picture)
	assert.Equal(t, []byte{1, 2, 3}, tags.Picture.Data)

	le := binary.LittleEndian
	vc := le.AppendUint32(nil, 0)
	vc = le.AppendUint32(vc, 2)
	for _, entry := range []string{"TITLE=Opening", "TITLE=   "} {
		vc = le.AppendUint32(vc, uint32(len(entry)))
		vc = append(vc, entry...)
	}
	var vt audioTags
	vt.vorbisComments(vc)
	assert.Equal(t, "Opening", vt.Title)
}

func TestITunesIntegerRepresentations(t *testing.T) {
	data := func(kind uint32, v []byte) []byte {
		header := binary.BigEndian.AppendUint32(nil, kind)
		return append(append(header, 0, 0, 0, 0), v...)
	}
	assert.Equal(t, "123", iTunesID(data(0, []byte{123})))
	assert.Equal(t, "18446744073709551615", iTunesID(data(22, binary.BigEndian.AppendUint64(nil, math.MaxUint64))))
	assert.Empty(t, iTunesID(data(21, []byte{0xff})))
	assert.Empty(t, iTunesID(data(1, []byte("123"))))
	assert.Empty(t, iTunesID(data(21, make([]byte, 4))))
}
