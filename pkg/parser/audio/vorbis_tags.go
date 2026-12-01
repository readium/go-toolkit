package audio

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"strings"

	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/fetcher"
)

// Vorbis strings and FLAC pictures carry unsigned 32-bit lengths. Take each
// field from an already bounded block or packet, before allocating or decoding.
func takeField(b *[]byte, order binary.ByteOrder) ([]byte, bool) {
	if len(*b) < 4 {
		return nil, false
	}
	n := int64(order.Uint32(*b))
	data := (*b)[4:]
	if n > int64(len(data)) {
		return nil, false
	}
	*b = data[n:]
	return data[:n], true
}

func vorbisPicture(b []byte) *tag.Picture {
	if len(b) < 4 {
		return nil
	}
	b = b[4:] // picture type
	if _, ok := takeField(&b, binary.BigEndian); !ok {
		return nil
	} // MIME
	if _, ok := takeField(&b, binary.BigEndian); !ok || len(b) < 16 {
		return nil
	} // description
	b = b[16:] // width, height, depth, palette size
	data, ok := takeField(&b, binary.BigEndian)
	if !ok || len(data) == 0 || len(data) > maxTagBytes {
		return nil
	}
	return &tag.Picture{Data: data}
}

func (t *audioTags) vorbisComments(b []byte) {
	if _, ok := takeField(&b, binary.LittleEndian); !ok || len(b) < 4 {
		return
	}
	n := binary.LittleEndian.Uint32(b)
	b = b[4:]
	if n > maxChapters*2+256 {
		return
	}
	var description, performer string
	for range n {
		field, ok := takeField(&b, binary.LittleEndian)
		if !ok {
			break
		}
		k, v, ok := bytes.Cut(field, []byte("="))
		if !ok || len(k) > 128 {
			continue
		}
		key := strings.ToLower(string(k))
		if key == "metadata_block_picture" {
			if decoded, err := base64.StdEncoding.DecodeString(string(v)); err == nil {
				if p := vorbisPicture(decoded); p != nil {
					t.Picture = p
				}
			}
			continue
		}
		if len(v) > maxTagText {
			continue
		}
		value := strings.TrimSpace(string(v))
		if value == "" {
			continue
		}
		switch key {
		case "title":
			t.Title = value
		case "album":
			t.Album = value
		case "artist":
			t.Artist = value
		case "albumartist":
			t.AlbumArtist = value
		case "composer":
			t.Composer = value
		case "performer":
			performer = value
		case "genre":
			t.Genre = value
		case "comment":
			t.Comment = value
		case "description":
			description = value
		default:
			if strings.HasPrefix(key, "chapter") {
				if t.Raw == nil {
					t.Raw = make(map[string]any)
				}
				if _, exists := t.Raw[key]; exists || len(t.Raw) < 2*maxChapters {
					t.Raw[key] = value
				}
			}
		}
	}
	t.Comment = firstNonEmpty(t.Comment, description)
	t.Composer = firstNonEmpty(t.Composer, performer, t.Artist)
}

func flacTags(ctx context.Context, res fetcher.Resource, size int64) *audioTags {
	t := &audioTags{}
	for off := int64(4); size-off >= 4; {
		h := readRange(ctx, res, off, 4)
		if len(h) != 4 {
			break
		}
		n := int64(h[1])<<16 | int64(h[2])<<8 | int64(h[3])
		off += 4
		if n > size-off {
			break
		}
		if n <= maxTagBytes {
			switch h[0] & 0x7f {
			case 4:
				t.vorbisComments(readRange(ctx, res, off, n))
			case 6:
				if p := vorbisPicture(readRange(ctx, res, off, n)); p != nil {
					t.Picture = p
				}
			}
		}
		off += n
		if h[0]&0x80 != 0 {
			break
		}
	}
	return t
}

// The Ogg checksum uses the non-reflected CRC-32 polynomial and starts at zero.
var oggCRC = func() (table [256]uint32) {
	for i := range table {
		v := uint32(i) << 24
		for range 8 {
			if v>>31 != 0 {
				v = v<<1 ^ 0x04c11db7
			} else {
				v <<= 1
			}
		}
		table[i] = v
	}
	return table
}()

func oggChecksum(parts ...[]byte) uint32 {
	var crc uint32
	for _, p := range parts {
		for _, b := range p {
			crc = crc<<8 ^ oggCRC[byte(crc>>24)^b]
		}
	}
	return crc
}

type oggStream struct {
	packet  []byte
	packets int
}

// Reassemble header packets by logical stream, including comments spanning
// pages. Only Opus and Vorbis streams carry Vorbis comments (in their second
// packet, following the identification packet), so stop once all beginning-of-
// stream candidates have been checked instead of scanning audio pages.
func oggTags(ctx context.Context, res fetcher.Resource, size int64) *audioTags {
	streams := make(map[uint32]oggStream)
	limit := min(size, int64(maxTagBytes))
	for off := int64(0); limit-off >= 27; {
		h := readRange(ctx, res, off, 27)
		if len(h) != 27 || string(h[:4]) != "OggS" || h[4] != 0 {
			return nil
		}
		bos := h[5]&0x02 != 0
		if !bos && len(streams) == 0 {
			return nil
		}
		off += 27
		segments := int64(h[26])
		if segments > limit-off {
			return nil
		}
		lacing := readRange(ctx, res, off, segments)
		if int64(len(lacing)) != segments {
			return nil
		}
		off += segments
		var n int64
		for _, sz := range lacing {
			n += int64(sz)
		}
		if n > limit-off {
			return nil
		}
		b := readRange(ctx, res, off, n)
		if int64(len(b)) != n {
			return nil
		}
		off += n
		// The checksum field is zero when calculating the checksum.
		if oggChecksum(h[:22], []byte{0, 0, 0, 0}, h[26:], lacing, b) != binary.LittleEndian.Uint32(h[22:26]) {
			return nil
		}
		serial := binary.LittleEndian.Uint32(h[14:18])
		continued := h[5]&0x01 != 0
		var st oggStream
		if bos {
			if continued || len(streams) >= 64 {
				return nil
			}
			if _, exists := streams[serial]; exists {
				return nil
			}
		} else {
			var ok bool
			if st, ok = streams[serial]; !ok {
				continue
			}
			if continued != (len(st.packet) > 0) {
				return nil
			}
		}
		active := true
		for _, sz := range lacing {
			st.packet = append(st.packet, b[:sz]...)
			b = b[sz:]
			if sz == 255 {
				continue
			}
			for _, prefix := range []string{"OpusTags", "\x03vorbis"} {
				if bytes.HasPrefix(st.packet, []byte(prefix)) {
					t := &audioTags{}
					t.vorbisComments(st.packet[len(prefix):])
					return t
				}
			}
			if st.packets > 0 || (!bytes.HasPrefix(st.packet, []byte("OpusHead")) && !bytes.HasPrefix(st.packet, []byte("\x01vorbis"))) {
				active = false
				break
			}
			st.packets++
			st.packet = nil
		}
		if active {
			streams[serial] = st
		} else {
			delete(streams, serial)
			if !bos && len(streams) == 0 {
				return nil
			}
		}
	}
	return nil
}
