package audio

import (
	"bytes"
	"context"
	"encoding/binary"

	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/fetcher"
)

// Decode only the frames consumed by the manifest. Validate the frame sizes
// before handing the bounded text frames to the ID3 decoder.
func id3Tags(ctx context.Context, res fetcher.Resource, start, end int64) *audioTags {
	h := readRange(ctx, res, start, 10)
	if len(h) != 10 || string(h[:3]) != "ID3" || h[3] < 2 || h[3] > 4 {
		return nil
	}
	version := h[3]
	size := syncsafe(h[6:])
	if size <= 0 || size > maxTagBytes || end-start < 10 || int64(size) > end-start-10 {
		return nil
	}
	body := readRange(ctx, res, start+10, int64(size))
	if len(body) != size {
		return nil
	}
	if version < 4 && h[5]&0x80 != 0 {
		body = deunsync(body)
	}
	if h[5]&0x40 != 0 {
		if version == 2 || len(body) < 4 {
			return nil
		}
		skip := int64(syncsafe(body[:4]))
		if version == 3 {
			skip = 4 + int64(binary.BigEndian.Uint32(body))
		}
		if skip < 4 || skip > int64(len(body)) {
			return nil
		}
		body = body[skip:]
	}

	clean := append([]byte(nil), h...)
	clean[5] = 0
	seen := map[string]bool{}
	var picture *tag.Picture
	for len(body) >= 6 && body[0] != 0 {
		if ctx.Err() != nil {
			return nil
		}
		headerSize, nameLen := 10, 4
		if version == 2 {
			headerSize, nameLen = 6, 3
		}
		if len(body) < headerSize {
			return nil
		}
		id := string(body[:nameLen])
		n := int64(0)
		switch version {
		case 2:
			n = int64(body[3])<<16 | int64(body[4])<<8 | int64(body[5])
		case 3:
			n = int64(binary.BigEndian.Uint32(body[4:8]))
		case 4:
			n = int64(syncsafe(body[4:8]))
		}
		if n < 0 || n > int64(len(body)-headerSize) {
			return nil
		}
		head := body[:headerSize]
		frame := body[headerSize : headerSize+int(n)]
		body = body[headerSize+int(n):]
		if seen[id] || len(frame) == 0 {
			continue
		}
		switch id {
		case "PIC", "APIC":
		case "TCO", "TCON":
			if len(frame) > 1024 {
				continue
			}
		case "TT2", "TIT2", "TP1", "TPE1", "TAL", "TALB", "TP2", "TPE2", "TCM", "TCOM", "COM", "COMM":
			if len(frame) > maxTagText {
				continue
			}
		default:
			continue
		}
		if version == 3 {
			flags := head[9]
			if flags&^byte(0x20) != 0 {
				continue
			} // encrypted or compressed
			if flags&0x20 != 0 {
				frame = frame[1:]
			} // grouping identity
		}
		if version == 4 {
			flags := head[9]
			if flags&^byte(0x43) != 0 {
				continue
			}
			if flags&2 != 0 || h[5]&0x80 != 0 {
				frame = deunsync(frame)
			}
			if flags&0x40 != 0 {
				frame = frame[1:]
			}
			if flags&1 != 0 {
				if len(frame) < 4 {
					continue
				}
				frame = frame[4:] // data length indicator
			}
		}
		if len(frame) == 0 {
			continue
		}
		if id == "APIC" || id == "PIC" {
			if picture = id3Picture(frame, version); picture != nil {
				seen[id] = true
			}
			continue
		}
		seen[id] = true
		offset := len(clean)
		clean = append(clean, head...)
		switch version {
		case 3:
			binary.BigEndian.PutUint32(clean[offset+4:offset+8], uint32(len(frame)))
			clean[offset+9] = 0
		case 4:
			putSyncsafe(clean[offset+4:offset+8], len(frame))
			clean[offset+9] = 0
		}
		clean = append(clean, frame...)
	}
	if len(seen) == 0 {
		return nil
	}
	if len(clean) == 10 {
		return &audioTags{Picture: picture}
	}
	clean = append(clean, make([]byte, 10)...) // tag padding
	putSyncsafe(clean[6:10], len(clean)-10)
	m, err := tag.ReadID3v2Tags(bytes.NewReader(clean))
	if err != nil {
		return nil
	}
	tags := tagsFromID3(m)
	tags.Picture = picture
	return tags
}

// PIC and APIC have a terminated description followed immediately by the
// image. Its first byte can also be zero (as in AVIF). Consume exactly one
// terminator, respecting UTF-16 code-unit alignment.
func id3Picture(frame []byte, version byte) *tag.Picture {
	if len(frame) < 2 {
		return nil
	}
	encoding := frame[0]
	var b []byte
	if version == 2 {
		if len(frame) < 5 || string(frame[1:4]) == "-->" {
			return nil
		}
		b = frame[5:] // encoding, 3-byte format, picture type
	} else {
		mime, rest, ok := bytes.Cut(frame[1:], []byte{0})
		if !ok || string(mime) == "-->" || len(rest) < 1 {
			return nil
		}
		b = rest[1:] // picture type
	}
	switch encoding {
	case 0, 3: // Latin-1 or UTF-8
		if i := bytes.IndexByte(b, 0); i >= 0 && i+1 < len(b) {
			return &tag.Picture{Data: b[i+1:]}
		}
	case 1, 2: // UTF-16
		for i := 0; i+2 < len(b); i += 2 {
			if b[i] == 0 && b[i+1] == 0 {
				return &tag.Picture{Data: b[i+2:]}
			}
		}
	}
	return nil
}

func syncsafe(b []byte) int {
	if (b[0]|b[1]|b[2]|b[3])&0x80 != 0 {
		return -1
	}
	return int(b[0])<<21 | int(b[1])<<14 | int(b[2])<<7 | int(b[3])
}

func putSyncsafe(b []byte, n int) {
	for i := 3; i >= 0; i-- {
		b[i] = byte(n & 0x7f)
		n >>= 7
	}
}

func deunsync(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte{0xff, 0}, []byte{0xff})
}
