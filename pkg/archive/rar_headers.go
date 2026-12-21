package archive

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
)

var (
	// RAR 1.5–4.x magic signature ("Rar!\x1a\x07\x00").
	rarSig15 = []byte{0x52, 0x61, 0x72, 0x21, 0x1a, 0x07, 0x00}
	// RAR 5.0+ magic signature ("Rar!\x1a\x07\x01\x00").
	rarSig50 = []byte{0x52, 0x61, 0x72, 0x21, 0x1a, 0x07, 0x01, 0x00}
)

const rarMaxSigLen = 8

// isRARSignature reports whether prefix begins with a RAR 1.5–4.x or RAR 5.0+
// archive signature.
func isRARSignature(prefix []byte) bool {
	return bytes.HasPrefix(prefix, rarSig50) || bytes.HasPrefix(prefix, rarSig15)
}

// rarBlockMeta holds low-level block metadata extracted by scanning RAR4/RAR5
// headers directly. rardecode/v2 does not export the compression method, raw
// payload offset, or CRC32 on FileHeader; this metadata enables O(1) seekable
// reads and sendfile streaming for stored unencrypted entries, CRC32Checksum(),
// and raw compressed access for non-solid compressed entries.
type rarBlockMeta struct {
	stored     bool
	solid      bool
	encrypted  bool
	multiBlock bool
	nonUTF8    bool
	dataOffset int64
	packedSize int64
	crc32      *uint32
}

// scanRARHeaders walks RAR4 or RAR5 block headers over ra without reading
// packed file payloads, returning one rarBlockMeta per first file block in
// archive order (matching rardecode.List). It returns (nil, false) when
// headers are encrypted, malformed, or begin after an SFX stub; callers fall
// back gracefully to pure rardecode/v2 reads.
func scanRARHeaders(ra io.ReaderAt, size int64) ([]rarBlockMeta, bool) {
	if ra == nil || size < int64(len(rarSig15)) {
		return nil, false
	}
	var sig [rarMaxSigLen]byte
	n, err := ra.ReadAt(sig[:], 0)
	if err != nil && err != io.EOF {
		return nil, false
	}
	if n >= len(rarSig50) && bytes.Equal(sig[:len(rarSig50)], rarSig50) {
		return scanRAR50Headers(ra, size)
	}
	if n >= len(rarSig15) && bytes.Equal(sig[:len(rarSig15)], rarSig15) {
		return scanRAR15Headers(ra, size)
	}
	return nil, false
}

const (
	rar15BlockArc     = 0x73
	rar15BlockFile    = 0x74
	rar15BlockService = 0x7a
	rar15BlockEnd     = 0x7b

	rar15BlockHasData = 0x8000
	rar15ArcComment   = 0x0002
	rar15ArcEncrypted = 0x0080

	rar15FileSplitBefore = 0x0001
	rar15FileSplitAfter  = 0x0002
	rar15FileEncrypted   = 0x0004
	rar15FileSolid       = 0x0010
	rar15FileLargeData   = 0x0100
	rar15FileUnicode     = 0x0200
)

func scanRAR15Headers(ra io.ReaderAt, size int64) ([]rarBlockMeta, bool) {
	off := int64(len(rarSig15))
	var hdr7 [7]byte
	var metas []rarBlockMeta

	// First block must be the archive header (0x73).
	if off+7 > size {
		return nil, false
	}
	if _, err := readFullAt(ra, hdr7[:], off); err != nil {
		return nil, false
	}
	htype := hdr7[2]
	flags := binary.LittleEndian.Uint16(hdr7[3:5])
	hdrSize := int64(binary.LittleEndian.Uint16(hdr7[5:7]))
	if htype != rar15BlockArc {
		return nil, false
	}
	if flags&rar15ArcEncrypted != 0 {
		// Encrypted headers cannot be scanned without decrypting.
		return nil, false
	}
	if flags&rar15ArcComment != 0 {
		if hdrSize < 13 {
			return nil, false
		}
		hdrSize = 13
	} else if hdrSize < 7 {
		return nil, false
	}
	if hdrSize > size-off {
		return nil, false
	}
	off += hdrSize

	for off < size {
		if size-off < 7 {
			break
		}
		if _, err := readFullAt(ra, hdr7[:], off); err != nil {
			return nil, false
		}
		htype = hdr7[2]
		flags = binary.LittleEndian.Uint16(hdr7[3:5])
		hdrSize = int64(binary.LittleEndian.Uint16(hdr7[5:7]))
		if hdrSize < 7 || hdrSize > size-off {
			return nil, false
		}
		if htype == rar15BlockEnd {
			return metas, true
		}

		bodyLen := hdrSize - 7
		var dataSize int64
		dataOffset := off + hdrSize

		switch htype {
		case rar15BlockFile:
			if flags&rar15BlockHasData == 0 || bodyLen < 25 {
				return nil, false
			}
			// Only the fixed 33-byte prefix of the file header body is needed.
			need := min(bodyLen, 33)
			var body [33]byte
			if _, err := readFullAt(ra, body[:need], off+7); err != nil {
				return nil, false
			}
			packLow := binary.LittleEndian.Uint32(body[0:4])
			crcVal := binary.LittleEndian.Uint32(body[9:13])
			method := body[18] - 0x30
			dataSize = int64(packLow)
			if flags&rar15FileLargeData != 0 {
				if need < 33 {
					return nil, false
				}
				highPack := binary.LittleEndian.Uint32(body[25:29])
				if highPack > math.MaxInt32 {
					return nil, false
				}
				dataSize |= int64(highPack) << 32
			}
			splitBefore := flags&rar15FileSplitBefore != 0
			splitAfter := flags&rar15FileSplitAfter != 0
			encrypted := flags&rar15FileEncrypted != 0
			solid := flags&rar15FileSolid != 0

			if !splitBefore {
				crcCopy := crcVal
				metas = append(metas, rarBlockMeta{
					stored:     method == 0,
					solid:      solid,
					encrypted:  encrypted,
					multiBlock: splitAfter,
					nonUTF8:    flags&rar15FileUnicode == 0,
					dataOffset: dataOffset,
					packedSize: dataSize,
					crc32:      &crcCopy,
				})
			} else if len(metas) > 0 {
				metas[len(metas)-1].multiBlock = true
			}

		case rar15BlockService:
			if flags&rar15BlockHasData != 0 {
				if bodyLen < 4 {
					return nil, false
				}
				need := min(bodyLen, 29)
				var body [29]byte
				if _, err := readFullAt(ra, body[:need], off+7); err != nil {
					return nil, false
				}
				dataSize = int64(binary.LittleEndian.Uint32(body[0:4]))
				if flags&rar15FileLargeData != 0 && need >= 29 {
					highPack := binary.LittleEndian.Uint32(body[25:29])
					if highPack > math.MaxInt32 {
						return nil, false
					}
					dataSize |= int64(highPack) << 32
				}
			}

		default:
			if flags&rar15BlockHasData != 0 {
				if bodyLen < 4 {
					return nil, false
				}
				var sz [4]byte
				if _, err := readFullAt(ra, sz[:], off+7); err != nil {
					return nil, false
				}
				dataSize = int64(binary.LittleEndian.Uint32(sz[:]))
			}
		}

		if dataSize < 0 || dataSize > size-dataOffset {
			return nil, false
		}
		off = dataOffset + dataSize
	}

	return metas, true
}

const (
	rar50BlockArc     = 1
	rar50BlockFile    = 2
	rar50BlockEncrypt = 4
	rar50BlockEnd     = 5

	rar50FlagHasExtra     = 0x0001
	rar50FlagHasData      = 0x0002
	rar50FlagDataNotFirst = 0x0008
	rar50FlagDataNotLast  = 0x0010

	rar50FileHasUnixMtime = 0x0002
	rar50FileHasCRC32     = 0x0004

	rar50CompSolid  = 0x0040
	rar50CompMethod = 0x0380

	rar50ExtraCrypt       = 1
	rar50ExtraCryptUseMac = 0x0002

	rar50MaxHeaderSize = 0x200000 // 2 MiB, matches RAR5 spec & rardecode
)

func scanRAR50Headers(ra io.ReaderAt, size int64) ([]rarBlockMeta, bool) {
	off := int64(len(rarSig50))
	var metas []rarBlockMeta
	var lead [14]byte // 4-byte CRC + up to 10-byte uvarint header size

	for off < size {
		avail := min(int64(len(lead)), size-off)
		if avail < 6 {
			return nil, false
		}
		if _, err := readFullAt(ra, lead[:avail], off); err != nil {
			return nil, false
		}
		hdrSize, vlen := binary.Uvarint(lead[4:avail])
		if vlen <= 0 || hdrSize < 2 || hdrSize > rar50MaxHeaderSize {
			return nil, false
		}
		hdrStart := off + 4 + int64(vlen)
		if int64(hdrSize) > size-hdrStart {
			return nil, false
		}
		dataOffset := hdrStart + int64(hdrSize)

		buf := make([]byte, hdrSize)
		if _, err := readFullAt(ra, buf, hdrStart); err != nil {
			return nil, false
		}

		b := buf
		htype, ok := takeUvarint(&b)
		if !ok {
			return nil, false
		}
		flags, ok := takeUvarint(&b)
		if !ok {
			return nil, false
		}
		var extraSize uint64
		if flags&rar50FlagHasExtra != 0 {
			extraSize, ok = takeUvarint(&b)
			if !ok {
				return nil, false
			}
		}
		var dataSize int64
		if flags&rar50FlagHasData != 0 {
			ds, ok := takeUvarint(&b)
			if !ok || ds > math.MaxInt64 {
				return nil, false
			}
			dataSize = int64(ds)
		}
		if extraSize > uint64(len(b)) {
			return nil, false
		}
		data := b[:len(b)-int(extraSize)]
		extraBuf := b[len(b)-int(extraSize):]

		switch htype {
		case rar50BlockEncrypt:
			// Encrypted headers cannot be scanned without decrypting.
			return nil, false
		case rar50BlockEnd:
			return metas, true
		case rar50BlockFile:
			fileFlags, ok := takeUvarint(&data)
			if !ok {
				return nil, false
			}
			// Unpacked size
			if _, ok := takeUvarint(&data); !ok {
				return nil, false
			}
			// Attributes
			if _, ok := takeUvarint(&data); !ok {
				return nil, false
			}
			if fileFlags&rar50FileHasUnixMtime != 0 {
				if len(data) < 4 {
					return nil, false
				}
				data = data[4:]
			}
			var crcPtr *uint32
			if fileFlags&rar50FileHasCRC32 != 0 {
				if len(data) < 4 {
					return nil, false
				}
				crcVal := binary.LittleEndian.Uint32(data[:4])
				crcPtr = &crcVal
				data = data[4:]
			}
			compFlags, ok := takeUvarint(&data)
			if !ok {
				return nil, false
			}
			solid := compFlags&rar50CompSolid != 0
			method := (compFlags & rar50CompMethod) >> 7

			var encrypted bool
			for len(extraBuf) > 0 {
				recSize, ok := takeUvarint(&extraBuf)
				if !ok || recSize > uint64(len(extraBuf)) {
					return nil, false
				}
				rec := extraBuf[:recSize]
				extraBuf = extraBuf[recSize:]
				ftype, ok := takeUvarint(&rec)
				if !ok {
					return nil, false
				}
				if ftype == rar50ExtraCrypt {
					encrypted = true
					ver, ok1 := takeUvarint(&rec)
					cflags, ok2 := takeUvarint(&rec)
					if ok1 && ok2 && ver == 0 && cflags&rar50ExtraCryptUseMac != 0 {
						// Checksum field holds a MAC, not raw CRC32.
						crcPtr = nil
					}
				}
			}

			splitBefore := flags&rar50FlagDataNotFirst != 0
			splitAfter := flags&rar50FlagDataNotLast != 0
			if !splitBefore {
				metas = append(metas, rarBlockMeta{
					stored:     method == 0,
					solid:      solid,
					encrypted:  encrypted,
					multiBlock: splitAfter,
					dataOffset: dataOffset,
					packedSize: dataSize,
					crc32:      crcPtr,
				})
			} else if len(metas) > 0 {
				metas[len(metas)-1].multiBlock = true
			}
		}

		if dataSize < 0 || dataSize > size-dataOffset {
			return nil, false
		}
		off = dataOffset + dataSize
	}

	return metas, true
}

func takeUvarint(b *[]byte) (uint64, bool) {
	v, n := binary.Uvarint(*b)
	if n <= 0 {
		return 0, false
	}
	*b = (*b)[n:]
	return v, true
}

func readFullAt(ra io.ReaderAt, buf []byte, off int64) (int, error) {
	n, err := ra.ReadAt(buf, off)
	if err == io.EOF && n == len(buf) {
		return n, nil
	}
	return n, err
}
