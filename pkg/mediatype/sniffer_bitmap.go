package mediatype

import (
	"bytes"
	"encoding/binary"
)

func readPrefix(ctx SnifferContext, n int) []byte {
	if ctx.content == nil {
		return nil
	}
	r := ctx.Stream()
	if r == nil {
		return nil
	}
	buf := make([]byte, n)
	read := 0
	for read < n {
		nr, err := r.Read(buf[read:])
		read += nr
		if err != nil {
			break
		}
	}
	return buf[:read]
}

func (s SnifferContext) hintsTellAKind() bool {
	for _, mt := range s.MediaTypes() {
		if !mt.Equal(&Binary) {
			return true
		}
	}
	if len(s.fileExtensions) > 0 {
		extOnly := SnifferContext{fileExtensions: s.fileExtensions}
		if mt := SniffKnown(extOnly); mt != nil && !mt.Equal(&Binary) {
			return true
		}
		if mt := SniffSystem(extOnly); mt != nil && !mt.Equal(&Binary) {
			return true
		}
	}
	return false
}

func bitmapOfSignature(b []byte) *MediaType {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return &PNG
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return &JPEG
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return &GIF
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return &WEBP
	case len(b) >= 4 && (bytes.Equal(b[:4], []byte{'I', 'I', '*', 0}) || bytes.Equal(b[:4], []byte{'M', 'M', 0, '*'})):
		return &TIFF
	case (len(b) >= 2 && b[0] == 0xff && b[1] == 0x0a) ||
		(len(b) >= 12 && bytes.Equal(b[:12], []byte{0x00, 0x00, 0x00, 0x0c, 'J', 'X', 'L', ' ', 0x0d, 0x0a, 0x87, 0x0a})):
		return &JXL
	case len(b) >= 6 && bytes.Equal(b[:4], []byte("8BPS")):
		ver := binary.BigEndian.Uint16(b[4:6])
		if ver == 1 || ver == 2 {
			return &PSD
		}
	case len(b) >= 18 && b[0] == 'B' && b[1] == 'M':
		dibSize := binary.LittleEndian.Uint32(b[14:18])
		switch dibSize {
		case 12, 40, 52, 56, 64, 108, 124:
			return &BMP
		}
	case len(b) >= 12 && bytes.Equal(b[4:8], []byte("ftyp")):
		boxSize := int(binary.BigEndian.Uint32(b[:4]))
		if boxSize >= 16 {
			end := min(boxSize, len(b))
			if bytes.Equal(b[8:12], []byte("avif")) || bytes.Equal(b[8:12], []byte("avis")) {
				return &AVIF
			}
			for off := 16; off+4 <= end; off += 4 {
				if bytes.Equal(b[off:off+4], []byte("avif")) || bytes.Equal(b[off:off+4], []byte("avis")) {
					return &AVIF
				}
			}
		}
	}
	return nil
}
