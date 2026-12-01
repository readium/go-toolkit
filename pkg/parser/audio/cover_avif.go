package audio

import (
	"context"
	"encoding/binary"
	"image"
	"math"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
)

// AVIF stores dimensions in a property associated with the primary image.
// Other images in the same container (such as thumbnails) can have their own
// dimensions. Walk only the metadata boxes needed to identify the cover.
func avifCoverConfig(ctx context.Context, data []byte) image.Config {
	res := fetcher.NewBytesResource(manifest.Link{}, func() []byte { return data })
	root := mp4Box{ctx: ctx, res: res, end: int64(len(data))}
	const maxMetaSize = 256 << 10
	count := 0
	for typ, box := range root.children() {
		count++
		if count == 1 && (typ != "ftyp" || !avifBrand(box.payload(1024))) {
			break
		}
		if count > 128 {
			break
		}
		if typ != "meta" {
			continue
		}
		if box.end-box.start < 4 || box.end-box.start > maxMetaSize {
			break
		}
		box.start += 4 // FullBox version and flags
		id := avifPrimaryID(box.child("pitm").payload(8))
		if id == 0 || !avifImageItem(box.child("iinf"), id) {
			break
		}
		properties := box.child("iprp")
		for name, assoc := range properties.children() {
			if name == "ipma" {
				if indices := avifPropertyIndices(assoc.payload(maxMetaSize), id); len(indices) > 0 {
					return avifDimensions(properties.child("ipco"), indices)
				}
			}
		}
		break
	}
	return image.Config{}
}

func avifBrand(b []byte) bool {
	if len(b) < 8 || len(b)%4 != 0 {
		return false
	}
	for i := 0; i < len(b); i += 4 {
		if i != 4 && string(b[i:i+4]) == "avif" { // skip the minor version
			return true
		}
	}
	return false
}

func avifPrimaryID(b []byte) uint32 {
	switch {
	case len(b) == 6 && b[0] == 0:
		return uint32(binary.BigEndian.Uint16(b[4:]))
	case len(b) == 8 && b[0] == 1:
		return binary.BigEndian.Uint32(b[4:])
	}
	return 0
}

func avifImageItem(info mp4Box, primary uint32) bool {
	if info.end-info.start < 6 {
		return false
	}
	version := readRange(info.ctx, info.res, info.start, 1)
	if len(version) != 1 || version[0] > 1 {
		return false
	}
	headerSize := 6 + 2*int64(version[0]) // FullBox with a 16-bit (v0) or 32-bit (v1) item count
	if info.end-info.start < headerSize {
		return false
	}
	info.start += headerSize
	for typ, entry := range info.children() {
		if typ != "infe" {
			continue
		}
		b := readRange(entry.ctx, entry.res, entry.start, min(entry.end-entry.start, 14))
		var itemType string
		switch {
		case len(b) >= 12 && b[0] == 2 && uint32(binary.BigEndian.Uint16(b[4:])) == primary:
			itemType = string(b[8:12])
		case len(b) >= 14 && b[0] == 3 && binary.BigEndian.Uint32(b[4:]) == primary:
			itemType = string(b[10:14])
		default:
			continue
		}
		switch itemType {
		case "av01", "grid", "iden", "iovl":
			return true
		}
		return false
	}
	return false
}

// Each ipma entry associates an item with up to 255 one-based property
// indices. Versions 0 and 1 use different item ID widths, and flag 1 selects
// 15-bit indices in place of 7-bit indices.
func avifPropertyIndices(b []byte, primary uint32) map[uint16]bool {
	if len(b) < 8 || b[0] > 1 || binary.BigEndian.Uint32(b)&0xffffff > 1 {
		return nil
	}
	idBytes := 2 + 2*int(b[0])
	indexBytes := 1 + int(b[3])
	count := binary.BigEndian.Uint32(b[4:])
	b = b[8:]
	for range count {
		if len(b) < idBytes+1 {
			return nil
		}
		id := uint32(binary.BigEndian.Uint16(b))
		if idBytes == 4 {
			id = binary.BigEndian.Uint32(b)
		}
		n := int(b[idBytes]) * indexBytes
		b = b[idBytes+1:]
		if len(b) < n {
			return nil
		}
		if id == primary {
			indices := make(map[uint16]bool)
			for i := 0; i < n; i += indexBytes {
				index := uint16(b[i] & 0x7f)
				if indexBytes == 2 {
					index = binary.BigEndian.Uint16(b[i:]) & 0x7fff
				}
				indices[index] = true
			}
			return indices
		}
		b = b[n:]
	}
	return nil
}

func avifDimensions(properties mp4Box, indices map[uint16]bool) image.Config {
	var width, height uint32
	var rotated bool
	index := 0
	for typ, prop := range properties.children() {
		index++
		if index > 0x7fff || !indices[uint16(index)] {
			continue
		}
		switch typ {
		case "ispe":
			if b := prop.payload(12); len(b) == 12 && binary.BigEndian.Uint32(b) == 0 {
				width = binary.BigEndian.Uint32(b[4:])
				height = binary.BigEndian.Uint32(b[8:])
			}
		case "irot":
			if b := prop.payload(1); len(b) == 1 {
				rotated = b[0]&1 != 0
			}
		}
	}
	if rotated {
		width, height = height, width
	}
	if uint64(width) > math.MaxInt || uint64(height) > math.MaxInt {
		return image.Config{}
	}
	return image.Config{Width: int(width), Height: int(height)}
}
