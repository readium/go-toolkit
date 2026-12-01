package audio

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"testing"

	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/bmp"
)

func TestEmbeddedCoverFormats(t *testing.T) {
	webp, err := os.ReadFile("../../analyzer/testdata/animated.webp")
	require.NoError(t, err)
	avif, err := os.ReadFile("testdata/cover.avif")
	require.NoError(t, err)
	var bitmap bytes.Buffer
	require.NoError(t, bmp.Encode(&bitmap, image.NewRGBA(image.Rect(0, 0, 3, 5))))

	for _, tc := range []struct {
		ext           string
		mt            *mediatype.MediaType
		data          []byte
		width, height uint
	}{
		{"webp", &mediatype.WEBP, webp, 1000, 1000},
		{"bmp", &mediatype.BMP, bitmap.Bytes(), 3, 5},
		{"avif", &mediatype.AVIF, avif, 7, 5},
	} {
		t.Run(tc.ext, func(t *testing.T) {
			pic := &tag.Picture{Data: tc.data, MIMEType: "image/jpeg", Ext: "jpg"}
			factory := coverServiceFactory(t.Context(), pic)
			require.NotNil(t, factory)
			service := factory(pub.Context{}, false)
			link := service.Links()[0]
			assert.Equal(t, coverHref+"."+tc.ext, link.Href.String())
			assert.Equal(t, tc.mt, link.MediaType)
			assert.Equal(t, tc.width, link.Width)
			assert.Equal(t, tc.height, link.Height)
			resource, ok := service.Get(t.Context(), link)
			require.True(t, ok)
			defer resource.Close()
			data, rerr := resource.Read(t.Context(), 0, 0)
			require.Nil(t, rerr)
			assert.Equal(t, tc.data, data)
			// Mutating the tag buffer after building the factory must not alter the served cover.
			orig := pic.Data[0]
			pic.Data[0] ^= 0xff
			cloned, rerr := resource.Read(t.Context(), 0, 0)
			require.Nil(t, rerr)
			assert.Equal(t, orig, cloned[0])
			pic.Data[0] = orig
			pic.Data = tc.data[:16]
			assert.Nil(t, coverServiceFactory(t.Context(), pic))
		})
	}
}

func TestAVIFPrimaryImage(t *testing.T) {
	data, err := os.ReadFile("testdata/cover.avif")
	require.NoError(t, err)
	// FileTypeBox brands can identify AVIF through either the major brand
	// or a compatible brand. The minor version is a number.
	compatible := bytes.Clone(data)
	copy(compatible[8:12], "mif1")
	assert.Equal(t, image.Config{Width: 7, Height: 5}, avifCoverConfig(t.Context(), compatible))
	otherBrand := bytes.ReplaceAll(compatible, []byte("avif"), []byte("mif1"))
	copy(otherBrand[12:16], "avif")
	assert.Equal(t, image.Config{}, avifCoverConfig(t.Context(), otherBrand))
	otherCodec := bytes.Replace(data, []byte("av01"), []byte("hvc1"), 1)
	assert.Equal(t, image.Config{}, avifCoverConfig(t.Context(), otherCodec))

	// Two items share one property container. The primary item references
	// its own spatial extents and a quarter-turn rotation.
	be := binary.BigEndian
	spatial := func(w, h uint32) []byte {
		return testMP4Box("ispe", be.AppendUint32(be.AppendUint32(make([]byte, 4), w), h))
	}
	properties := append(spatial(2, 3), spatial(7, 5)...)
	properties = append(properties, testMP4Box("irot", []byte{1})...)
	r, size := bytesResource(properties)
	box := mp4Box{ctx: t.Context(), res: r, end: size}
	associations := []byte{1, 0, 0, 1, 0, 0, 0, 2} // 32-bit item IDs, 15-bit indices
	associations = append(be.AppendUint32(associations, 1), 1, 0, 1)
	associations = append(be.AppendUint32(associations, 65537), 2, 0x80, 2, 0, 3)
	assert.EqualValues(t, 65537, avifPrimaryID(be.AppendUint32([]byte{1, 0, 0, 0}, 65537)))
	indices := avifPropertyIndices(associations, 65537)
	assert.Equal(t, image.Config{Width: 5, Height: 7}, avifDimensions(box, indices))
	assert.Empty(t, avifPropertyIndices(associations[:len(associations)-1], 65537))

	// Truncated version 1 iinf (needs 8-byte header) is rejected cleanly.
	shortIinf, shortSize := bytesResource([]byte{1, 0, 0, 0, 0, 0})
	assert.False(t, avifImageItem(mp4Box{ctx: t.Context(), res: shortIinf, end: shortSize}, 1))
}

func TestID3KeepsAVIFLeadingBytes(t *testing.T) {
	avif, err := os.ReadFile("testdata/cover.avif")
	require.NoError(t, err)
	for _, version := range []byte{2, 3, 4} {
		for _, desc := range [][]byte{{0, 'A', 0}, {1, 0xff, 0xfe, 'A', 0, 0, 0}} {
			var frame, body []byte
			if version == 2 {
				frame = append([]byte{desc[0]}, "AVF"...)
			} else {
				frame = append([]byte{desc[0]}, "image/avif\x00"...)
			}
			frame = append(frame, 3) // front cover
			frame = append(frame, desc[1:]...)
			frame = append(frame, avif...)
			switch version {
			case 2:
				body = append([]byte("PIC"), 0, byte(len(frame)>>8), byte(len(frame)))
			case 3:
				body = binary.BigEndian.AppendUint32([]byte("APIC"), uint32(len(frame)))
				body = append(body, 0, 0)
			case 4:
				body = append([]byte("APIC"), make([]byte, 6)...)
				putSyncsafe(body[4:8], len(frame))
			}
			body = append(body, frame...)
			header := []byte{'I', 'D', '3', version, 0, 0, 0, 0, 0, 0}
			putSyncsafe(header[6:], len(body))
			resource, size := bytesResource(append(header, body...))
			tags := readAudioTags(t.Context(), resource, size)
			require.NotNil(t, tags)
			require.NotNil(t, tags.Picture)
			require.Equal(t, avif, tags.Picture.Data)
			require.NotNil(t, coverServiceFactory(t.Context(), tags.Picture))
		}
	}
}
