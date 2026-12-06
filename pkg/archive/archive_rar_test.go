package archive

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nwaples/rardecode/v2"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Minimal spec-compliant RAR4 & RAR5 test builders ---

type rarTestEntry struct {
	name          string
	data          []byte
	compressed    bool   // RAR5 LZ compressed payload (must provide rawData or use ASCII compression)
	rawData       []byte // overrides payload bytes directly
	unpackedSize  *int64 // overrides declared unpacked size when non-nil
	crc32Override *uint32
	solid         bool
	isDir         bool
	isSymlink     bool
	nonUTF8       bool // RAR4: omit fileUnicode flag
	encrypted     bool
	dictSizeBits  uint64 // RAR5: overrides compression dictionary size exponent bits (0..31)
}

func appendUvarint(b []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

// buildRAR5BlockHeader frames a RAR5 block header (without payload bytes).
func buildRAR5BlockHeader(htype, flags uint64, extra, data []byte, payloadLen int) []byte {
	var body []byte
	body = appendUvarint(body, htype)
	if len(extra) > 0 {
		flags |= rar50FlagHasExtra
	}
	if payloadLen > 0 {
		flags |= rar50FlagHasData
	}
	body = appendUvarint(body, flags)
	if len(extra) > 0 {
		body = appendUvarint(body, uint64(len(extra)))
	}
	if payloadLen > 0 {
		body = appendUvarint(body, uint64(payloadLen))
	}
	body = append(body, data...)
	body = append(body, extra...)

	var hdr []byte
	hdr = appendUvarint(hdr, uint64(len(body)))
	hdr = append(hdr, body...)

	sum := crc32.ChecksumIEEE(hdr)
	var out []byte
	out = binary.LittleEndian.AppendUint32(out, sum)
	out = append(out, hdr...)
	return out
}

// buildRAR5Block frames a single RAR5 block (CRC32 + header size + body + payload).
func buildRAR5Block(htype, flags uint64, extra, data, payload []byte) []byte {
	out := buildRAR5BlockHeader(htype, flags, extra, data, len(payload))
	return append(out, payload...)
}

// rar5BitWriter writes big-endian bits as expected by RAR5's bit reader.
type rar5BitWriter struct {
	buf  []byte
	curr byte
	bits uint8
}

func (w *rar5BitWriter) writeBits(v uint32, n uint8) {
	for i := int(n) - 1; i >= 0; i-- {
		w.curr = (w.curr << 1) | byte((v>>uint(i))&1)
		w.bits++
		if w.bits == 8 {
			w.buf = append(w.buf, w.curr)
			w.curr = 0
			w.bits = 0
		}
	}
}

func (w *rar5BitWriter) finish() ([]byte, int) {
	lastBits := 8
	if w.bits > 0 {
		lastBits = int(w.bits)
		w.curr <<= (8 - w.bits)
		w.buf = append(w.buf, w.curr)
		w.curr = 0
		w.bits = 0
	}
	return w.buf, lastBits
}

func frameRAR5CompressedBlock(payload []byte, lastBits int, lastBlock, hasTable bool) []byte {
	flags := byte((lastBits - 1) & 0x07)
	if lastBlock {
		flags |= 0x40
	}
	if hasTable {
		flags |= 0x80
	}
	n := len(payload)
	var sizeBytes []byte
	switch {
	case n <= 0xff:
		sizeBytes = []byte{byte(n)}
	case n <= 0xffff:
		flags |= 1 << 3
		sizeBytes = []byte{byte(n), byte(n >> 8)}
	default:
		flags |= 2 << 3
		sizeBytes = []byte{byte(n), byte(n >> 8), byte(n >> 16)}
	}
	hsum := byte(0x5a) ^ flags
	for _, b := range sizeBytes {
		hsum ^= b
	}
	out := make([]byte, 0, 2+len(sizeBytes)+len(payload))
	out = append(out, flags, hsum)
	out = append(out, sizeBytes...)
	out = append(out, payload...)
	return out
}

// compressRAR5Literals encodes arbitrary bytes as a valid RAR5 compressed block
// (method=1) using uniform 8-bit literal Huffman codes.
func compressRAR5Literals(data []byte) []byte {
	var bw rar5BitWriter
	// Pre-code bit lengths (20 × 4 bits):
	// sym 0 -> 2 (code 00), sym 8 -> 2 (code 01), sym 17 -> 2 (code 10), sym 19 -> 2 (code 11)
	var pre [20]byte
	pre[0] = 2
	pre[8] = 2
	pre[17] = 2
	pre[19] = 2
	for _, v := range pre {
		bw.writeBits(uint32(v), 4)
	}
	// Main table: 256 × length 8 (sym 8, repeat 138, repeat 117 => 1+138+117=256)
	bw.writeBits(0b01, 2)       // 8
	bw.writeBits(0b10, 2)       // sym 17 (repeat prev 11+127=138)
	bw.writeBits(127, 7)        // 138
	bw.writeBits(0b10, 2)       // sym 17 (repeat prev 11+106=117)
	bw.writeBits(106, 7)        // 117
	// Remaining 50 main + 64 offset + 16 lowoffset + 44 length = 174 zeros
	// (138 + 36 = 174)
	bw.writeBits(0b11, 2) // sym 19 (repeat zero 11+127=138)
	bw.writeBits(127, 7)
	bw.writeBits(0b11, 2) // sym 19 (repeat zero 11+25=36)
	bw.writeBits(25, 7)

	for _, b := range data {
		bw.writeBits(uint32(b), 8)
	}
	payload, lastBits := bw.finish()
	return frameRAR5CompressedBlock(payload, lastBits, true, true)
}

// compressRAR5RepeatZero encodes a RAR5 compressed stream consisting of one
// literal byte followed by LZ matches at distance 1, achieving true
// compression (packedSize << unpackedSize).
func compressRAR5RepeatedByte(b byte, count int) []byte {
	// Main table: sym b -> len 1 (code 0), sym 269 (lenSlot 7 -> length 9) -> len 1 (code 1).
	// Wait: use sym 262 (lenSlot 0 -> len 2) or sym 270 (lenSlot 8 -> len 10..11) etc.
	// Even better: sym b -> len 1 (code 0), sym 269 (lenSlot 7 -> len 9) -> len 1 (code 1).
	// Offset table: slot 0 (offset = 1) -> len 1 (code 0), slot 1 -> len 1 (code 1).
	var bw rar5BitWriter
	// Pre-code lengths: sym 0 -> 2 (00), sym 1 -> 2 (01), sym 18 -> 2 (10), sym 19 -> 2 (11)
	var pre [20]byte
	pre[0] = 2
	pre[1] = 2
	pre[18] = 2
	pre[19] = 2
	for _, v := range pre {
		bw.writeBits(uint32(v), 4)
	}

	writeZeros := func(n int) {
		for n > 0 {
			switch {
			case n >= 11:
				c := min(n, 138)
				bw.writeBits(0b11, 2)
				bw.writeBits(uint32(c-11), 7)
				n -= c
			case n >= 3:
				c := min(n, 10)
				bw.writeBits(0b10, 2)
				bw.writeBits(uint32(c-3), 3)
				n -= c
			default:
				bw.writeBits(0b00, 2)
				n--
			}
		}
	}

	// Main table (306 entries): sym b = 1, sym 269 (len 9) = 1
	writeZeros(int(b))
	bw.writeBits(0b01, 2) // len 1 for literal b
	writeZeros(269 - int(b) - 1)
	bw.writeBits(0b01, 2) // len 1 for sym 269 (decodeOffset slot 7 => length 9)
	writeZeros(306 - 270)

	// Offset table (64 entries): slot 0 = 1, slot 1 = 1
	bw.writeBits(0b01, 2) // slot 0 -> offset 1 (code 0)
	bw.writeBits(0b01, 2) // slot 1 -> offset 2 (code 1)
	writeZeros(62)

	// Low-offset (16) + length (44) = 60 zeros
	writeZeros(60)

	// Emit 1 literal b, then matches of length 9 at offset 1, then remaining literals.
	bw.writeBits(0, 1) // literal b
	rem := count - 1
	for rem >= 9 {
		bw.writeBits(1, 1) // sym 269 (length 9)
		bw.writeBits(0, 1) // offset slot 0 (distance 1)
		rem -= 9
	}
	for rem > 0 {
		bw.writeBits(0, 1) // literal b
		rem--
	}

	payload, lastBits := bw.finish()
	return frameRAR5CompressedBlock(payload, lastBits, true, true)
}

// compressRAR5SolidCopy emits a RAR5 compressed stream that copies `copyLen`
// bytes from `backDist` bytes earlier in the solid sliding window (must be in
// [1..4] or [5..8] via offset slot), then appends ASCII literals.
// Specifically, backDist must be in [1..4] (offset slot 0..3) and copyLen in [2..9] (main sym 262..269).
func compressRAR5SolidCopy(backDist, copyLen int, suffix []byte) []byte {
	// Main table: sym (262 + copyLen - 2) -> len 1 (code 0), plus 128 ASCII literals 0..127 -> len 8 (codes 10000000..11111111).
	// Kraft sum: 1*2^-1 + 128*2^-8 = 0.5 + 0.5 = 1.0 exact!
	matchSym := 262 + (copyLen - 2)
	var bw rar5BitWriter
	// Pre-code: sym 0 (len 3: 000), sym 1 (len 3: 001), sym 8 (len 3: 010),
	// sym 17 (len 3: 011), sym 18 (len 3: 100), sym 19 (len 3: 101)
	// Add dummy sym 2, 3 -> len 3 (110, 111) so Kraft sum = 8 * 2^-3 = 1.0.
	var pre [20]byte
	pre[0] = 3
	pre[1] = 3
	pre[2] = 3
	pre[3] = 3
	pre[8] = 3
	pre[17] = 3
	pre[18] = 3
	pre[19] = 3
	for _, v := range pre {
		bw.writeBits(uint32(v), 4)
	}

	// Main table (306): 0..127 -> len 8 (1 + 127 via sym 17 = 11+116)
	// Canonical 3-bit codes in symbol order:
	// 0:000, 1:001, 2:010, 3:011, 8:100, 17:101, 18:110, 19:111
	writeZeros := func(n int) {
		for n > 0 {
			switch {
			case n >= 11:
				c := min(n, 138)
				bw.writeBits(0b111, 3) // sym 19
				bw.writeBits(uint32(c-11), 7)
				n -= c
			case n >= 3:
				c := min(n, 10)
				bw.writeBits(0b110, 3) // sym 18
				bw.writeBits(uint32(c-3), 3)
				n -= c
			default:
				bw.writeBits(0b000, 3) // sym 0
				n--
			}
		}
	}

	bw.writeBits(0b100, 3) // sym 8
	bw.writeBits(0b101, 3) // sym 17 (repeat 8, 127 times: 127-11=116)
	bw.writeBits(116, 7)
	writeZeros(matchSym - 128)
	bw.writeBits(0b001, 3) // sym 1 (length 1 for matchSym)
	writeZeros(306 - matchSym - 1)

	// Offset table (64): slots 0..3 -> len 2 (codes 00..11 => offsets 1..4)
	for range 4 {
		bw.writeBits(0b010, 3) // sym 2 (code length 2)
	}
	writeZeros(60)
	// Low-offset (16) + length (44) = 60 zeros
	writeZeros(60)

	// Emit match copying from preceding solid file, then suffix ASCII bytes.
	bw.writeBits(0, 1)                 // matchSym (len 1, code 0)
	bw.writeBits(uint32(backDist-1), 2) // offset slot (len 2)
	for _, b := range suffix {
		bw.writeBits(0x80|uint32(b), 8) // ASCII literal (code 10000000 | b)
	}

	payload, lastBits := bw.finish()
	return frameRAR5CompressedBlock(payload, lastBits, true, true)
}

// calcRAR5Keys mirrors RAR5 PBKDF2-HMAC-SHA256 key derivation for test encryption.
func calcRAR5Keys(password string, salt []byte, kdfCount int) (key, hashKey, pwCheck []byte) {
	prf := hmac.New(sha256.New, []byte(password))
	_, _ = prf.Write(salt)
	_, _ = prf.Write([]byte{0, 0, 0, 1})
	t := prf.Sum(nil)
	u := bytes.Clone(t)

	iters := (1 << uint(kdfCount)) - 1
	keys := make([][]byte, 3)
	for i, n := range []int{iters, 16, 16} {
		for range n {
			prf.Reset()
			_, _ = prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range u {
				t[j] ^= u[j]
			}
		}
		keys[i] = bytes.Clone(t)
	}
	pw := keys[2]
	for i, v := range pw[8:] {
		pw[i&7] ^= v
	}
	pw = pw[:8]
	sum := sha256.Sum256(pw)
	pw = append(pw, sum[:4]...)
	return keys[0], keys[1], pw
}

func encryptAES256CBC(key, iv, plaintext []byte) []byte {
	pad := (aes.BlockSize - len(plaintext)%aes.BlockSize) % aes.BlockSize
	if pad > 0 {
		plaintext = append(bytes.Clone(plaintext), make([]byte, pad)...)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	out := make([]byte, len(plaintext))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(out, plaintext)
	return out
}

func buildRAR5Archive(t *testing.T, solid bool, headerPassword string, filePassword string, entries []rarTestEntry) []byte {
	t.Helper()
	var out []byte
	out = append(out, rarSig50...)

	var blockKey []byte
	salt := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	const kdfCount = 1 // 2 iterations — fast for tests

	appendBlock := func(htype, flags uint64, extra, data, payload []byte) {
		hdr := buildRAR5BlockHeader(htype, flags, extra, data, len(payload))
		if blockKey != nil {
			encHdr := encryptAES256CBC(blockKey, iv, hdr)
			out = append(out, iv...)
			out = append(out, encHdr...)
			out = append(out, payload...)
		} else {
			out = append(out, hdr...)
			out = append(out, payload...)
		}
	}

	if headerPassword != "" {
		k, _, pwCheck := calcRAR5Keys(headerPassword, salt, kdfCount)
		var encData []byte
		encData = appendUvarint(encData, 0) // enc version 0
		encData = appendUvarint(encData, 1) // enc5CheckPresent
		encData = append(encData, byte(kdfCount))
		encData = append(encData, salt...)
		encData = append(encData, pwCheck...)
		// Encryption header itself is unencrypted.
		out = append(out, buildRAR5Block(rar50BlockEncrypt, 0, nil, encData, nil)...)
		blockKey = k
	}

	// Main archive block (type 1)
	var arcFlags uint64
	if solid {
		arcFlags |= 0x0004 // arc5Solid
	}
	var arcData []byte
	arcData = appendUvarint(arcData, arcFlags)
	appendBlock(rar50BlockArc, 0, nil, arcData, nil)

	for _, e := range entries {
		var payload []byte
		switch {
		case e.rawData != nil:
			payload = e.rawData
		case e.compressed:
			payload = compressRAR5Literals(e.data)
		default:
			payload = e.data
		}

		var extra []byte
		if e.encrypted {
			pw := filePassword
			if pw == "" {
				pw = headerPassword
			}
			k, _, pwCheck := calcRAR5Keys(pw, salt, kdfCount)
			payload = encryptAES256CBC(k, iv, payload)

			var rec []byte
			rec = appendUvarint(rec, rar50ExtraCrypt)
			rec = appendUvarint(rec, 0) // version 0
			rec = appendUvarint(rec, 1) // check present, plain CRC (no MAC)
			rec = append(rec, byte(kdfCount))
			rec = append(rec, salt...)
			rec = append(rec, iv...)
			rec = append(rec, pwCheck...)
			extra = appendUvarint(extra, uint64(len(rec)))
			extra = append(extra, rec...)
		}
		if e.isSymlink {
			var rec []byte
			rec = appendUvarint(rec, 5) // file5ExtraRedirect
			rec = appendUvarint(rec, rardecode.LinkTypeUnixSymlink)
			rec = appendUvarint(rec, 0) // flags
			target := "target.txt"
			rec = appendUvarint(rec, uint64(len(target)))
			rec = append(rec, target...)
			extra = appendUvarint(extra, uint64(len(rec)))
			extra = append(extra, rec...)
		}

		var fileFlags uint64 = rar50FileHasCRC32
		if e.isDir {
			fileFlags |= 0x0001
		}
		unpSize := int64(len(e.data))
		if e.unpackedSize != nil {
			unpSize = *e.unpackedSize
		}
		crcVal := crc32.ChecksumIEEE(e.data)
		if e.crc32Override != nil {
			crcVal = *e.crc32Override
		}

		var compFlags uint64
		if e.solid {
			compFlags |= rar50CompSolid
		}
		if e.compressed || e.rawData != nil && e.compressed {
			compFlags |= 1 << 7 // method = 1
		}
		if e.dictSizeBits > 0 {
			compFlags |= (e.dictSizeBits & 0x1f) << 10
		}

		var fdata []byte
		fdata = appendUvarint(fdata, fileFlags)
		fdata = appendUvarint(fdata, uint64(unpSize))
		fdata = appendUvarint(fdata, 0o644) // attributes
		fdata = binary.LittleEndian.AppendUint32(fdata, crcVal)
		fdata = appendUvarint(fdata, compFlags)
		fdata = appendUvarint(fdata, 1) // HostOS Unix
		fdata = appendUvarint(fdata, uint64(len(e.name)))
		fdata = append(fdata, e.name...)

		appendBlock(rar50BlockFile, 0, extra, fdata, payload)
	}

	// End of archive block (type 5)
	var endData []byte
	endData = appendUvarint(endData, 0)
	appendBlock(rar50BlockEnd, 0, nil, endData, nil)

	return out
}

// buildRAR4Archive constructs a valid RAR 4.x archive with stored entries.
func buildRAR4Archive(t *testing.T, entries []rarTestEntry) []byte {
	t.Helper()
	var out []byte
	out = append(out, rarSig15...)

	// Main archive header (type 0x73, size 13)
	arcBody := make([]byte, 13-2)
	arcBody[0] = rar15BlockArc
	binary.LittleEndian.PutUint16(arcBody[1:3], 0)  // flags
	binary.LittleEndian.PutUint16(arcBody[3:5], 13) // header size
	arcCRC := uint16(crc32.ChecksumIEEE(arcBody))
	out = binary.LittleEndian.AppendUint16(out, arcCRC)
	out = append(out, arcBody...)

	for _, e := range entries {
		payload := e.data
		if e.rawData != nil {
			payload = e.rawData
		}
		unpSize := uint32(len(e.data))
		if e.unpackedSize != nil {
			unpSize = uint32(*e.unpackedSize)
		}
		crcVal := crc32.ChecksumIEEE(e.data)
		if e.crc32Override != nil {
			crcVal = *e.crc32Override
		}

		var flags uint16 = rar15BlockHasData
		if !e.nonUTF8 {
			flags |= rar15FileUnicode
		}
		if e.isDir {
			flags |= 0x00e0 // directory window mask
		}
		nameBytes := []byte(e.name)
		hdrSize := uint16(7 + 25 + len(nameBytes))

		var body []byte
		body = append(body, rar15BlockFile)
		body = binary.LittleEndian.AppendUint16(body, flags)
		body = binary.LittleEndian.AppendUint16(body, hdrSize)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(payload)))
		body = binary.LittleEndian.AppendUint32(body, unpSize)
		body = append(body, 3) // HostOS Unix
		body = binary.LittleEndian.AppendUint32(body, crcVal)
		body = binary.LittleEndian.AppendUint32(body, 0)    // DOS time
		body = append(body, 29)                             // unpack ver
		body = append(body, 0x30)                           // method 0 = store
		body = binary.LittleEndian.AppendUint16(body, uint16(len(nameBytes)))
		attr := uint32(0o644)
		if e.isSymlink {
			attr = 0o120777
		}
		body = binary.LittleEndian.AppendUint32(body, attr)
		body = append(body, nameBytes...)

		hcrc := uint16(crc32.ChecksumIEEE(body))
		out = binary.LittleEndian.AppendUint16(out, hcrc)
		out = append(out, body...)
		out = append(out, payload...)
	}

	// End of archive block (0x7b)
	endBody := make([]byte, 5)
	endBody[0] = rar15BlockEnd
	binary.LittleEndian.PutUint16(endBody[1:3], 0)
	binary.LittleEndian.PutUint16(endBody[3:5], 7)
	endCRC := uint16(crc32.ChecksumIEEE(endBody))
	out = binary.LittleEndian.AppendUint16(out, endCRC)
	out = append(out, endBody...)
	return out
}

func TestRAR5StoredAndCompressed(t *testing.T) {
	storedPayload := []byte("hello stored rar5 content")
	compPayload := bytes.Repeat([]byte("A"), 500)
	compRaw := compressRAR5RepeatedByte('A', 500)
	require.Less(t, len(compRaw), len(compPayload), "compressed stream should be smaller than uncompressed")

	litPayload := []byte("literal-compressed-rar5-entry-with-utf8-✓")
	litRaw := compressRAR5Literals(litPayload)

	arcBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "dir/", isDir: true},
		{name: "stored.txt", data: storedPayload},
		{name: "compressed.txt", data: compPayload, compressed: true, rawData: compRaw},
		{name: "sub/literals.txt", data: litPayload, compressed: true, rawData: litRaw},
		{name: "empty.txt", data: []byte{}},
		{name: "link.txt", data: []byte{}, isSymlink: true},
	})

	openers := map[string]func(t *testing.T) Archive{
		"bytes": func(t *testing.T) Archive {
			a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
			require.NoError(t, err)
			return a
		},
		"file": func(t *testing.T) Archive {
			p := filepath.Join(t.TempDir(), "test.rar")
			require.NoError(t, os.WriteFile(p, arcBytes, 0o600))
			u, err := url.FromFilepath(p)
			require.NoError(t, err)
			a, err := DefaultArchiveFactory{}.Open(t.Context(), u, "")
			require.NoError(t, err)
			return a
		},
		"reader": func(t *testing.T) Archive {
			a, err := DefaultArchiveFactory{}.OpenReader(t.Context(), bytesReaderAtCloser{bytes.NewReader(arcBytes)}, int64(len(arcBytes)), "", true)
			require.NoError(t, err)
			return a
		},
	}

	for mode, open := range openers {
		t.Run(mode, func(t *testing.T) {
			a := open(t)
			defer a.Close()

			assert.True(t, IsRAR(a))

			// Directories and symlinks must be excluded.
			var names []string
			for _, e := range a.Entries() {
				names = append(names, e.Path())
			}
			assert.Equal(t, []string{"stored.txt", "compressed.txt", "sub/literals.txt", "empty.txt"}, names)
			_, err := a.Entry("dir")
			assert.ErrorIs(t, err, fs.ErrNotExist)
			_, err = a.Entry("link.txt")
			assert.ErrorIs(t, err, fs.ErrNotExist)

			// Stored entry metadata, CRC32, Read, Stream, ranges, and StableEntry.
			se, err := a.Entry("stored.txt")
			require.NoError(t, err)
			assert.EqualValues(t, len(storedPayload), se.Length())
			assert.EqualValues(t, 0, se.CompressedLength())
			assert.True(t, se.CompressedAs(CompressionMethodStore))
			assert.False(t, se.CompressedAs(CompressionMethodRAR))
			assert.False(t, se.CompressedAs(CompressionMethodDeflate))
			require.NotNil(t, se.CRC32Checksum())
			assert.Equal(t, crc32.ChecksumIEEE(storedPayload), *se.CRC32Checksum())
			assert.Equal(t, mode == "file", se.(StableEntry).Stable())

			got, err := se.Read(0, 0)
			require.NoError(t, err)
			assert.Equal(t, storedPayload, got)

			gotRange, err := se.Read(6, 11)
			require.NoError(t, err)
			assert.Equal(t, storedPayload[6:12], gotRange)

			var sb bytes.Buffer
			n, err := se.Stream(&sb, 6, 11)
			require.NoError(t, err)
			assert.EqualValues(t, 6, n)
			assert.Equal(t, storedPayload[6:12], sb.Bytes())

			// Stored entry raw compressed methods fail.
			_, err = se.ReadCompressed()
			assert.Error(t, err)
			_, err = se.StreamCompressed(io.Discard)
			assert.Error(t, err)

			// Compressed entry metadata, CRC32, Read, Stream, ranges, and raw compressed access.
			ce, err := a.Entry("compressed.txt")
			require.NoError(t, err)
			assert.EqualValues(t, len(compPayload), ce.Length())
			assert.EqualValues(t, len(compRaw), ce.CompressedLength())
			assert.False(t, ce.CompressedAs(CompressionMethodStore))
			assert.True(t, ce.CompressedAs(CompressionMethodRAR))
			assert.False(t, ce.CompressedAs(CompressionMethodDeflate))
			require.NotNil(t, ce.CRC32Checksum())
			assert.Equal(t, crc32.ChecksumIEEE(compPayload), *ce.CRC32Checksum())

			got, err = ce.Read(0, 0)
			require.NoError(t, err)
			assert.Equal(t, compPayload, got)

			gotRange, err = ce.Read(100, 149)
			require.NoError(t, err)
			assert.Equal(t, compPayload[100:150], gotRange)

			sb.Reset()
			n, err = ce.Stream(&sb, 100, 149)
			require.NoError(t, err)
			assert.EqualValues(t, 50, n)
			assert.Equal(t, compPayload[100:150], sb.Bytes())

			// Out-of-bounds start returns empty without error.
			past, err := ce.Read(9999, 10010)
			require.NoError(t, err)
			assert.Empty(t, past)
			sb.Reset()
			n, err = ce.Stream(&sb, 9999, 10010)
			require.NoError(t, err)
			assert.Zero(t, n)

			// Decreasing range returns exact error string expected by fetcher.
			_, err = ce.Read(50, 10)
			require.Error(t, err)
			assert.Equal(t, "range not satisfiable", err.Error())
			_, err = ce.Stream(io.Discard, 50, 10)
			require.Error(t, err)
			assert.Equal(t, "range not satisfiable", err.Error())

			// Raw compressed bytes available for non-solid compressed entry; GZIP rejected.
			rawComp, err := ce.ReadCompressed()
			require.NoError(t, err)
			assert.Equal(t, compRaw, rawComp)
			sb.Reset()
			cn, err := ce.StreamCompressed(&sb)
			require.NoError(t, err)
			assert.EqualValues(t, len(compRaw), cn)
			assert.Equal(t, compRaw, sb.Bytes())

			_, err = ce.ReadCompressedGzip()
			assert.Error(t, err)
			_, err = ce.StreamCompressedGzip(io.Discard)
			assert.Error(t, err)

			// Literal compressed entry
			le, err := a.Entry("sub/literals.txt")
			require.NoError(t, err)
			got, err = le.Read(0, 0)
			require.NoError(t, err)
			assert.Equal(t, litPayload, got)

			// Empty entry
			ee, err := a.Entry("empty.txt")
			require.NoError(t, err)
			assert.Zero(t, ee.Length())
			got, err = ee.Read(0, 0)
			require.NoError(t, err)
			assert.Empty(t, got)
			n, err = ee.Stream(io.Discard, 0, 0)
			require.NoError(t, err)
			assert.Zero(t, n)
		})
	}
}

func TestRAR5SolidArchive(t *testing.T) {
	// Entry 0 writes "ABCD" (non-solid reset start of solid block).
	// Entry 1 (solid=true) copies "ABCD" from entry 0's sliding window + "-1!".
	// Entry 2 (solid=true) copies "-1!" (dist 3, len 3) from entry 1's sliding window + "-2!".
	// Neither entry 1 nor entry 2 can decode without the preceding solid stream!
	e0Data := []byte("ABCD")
	e1Data := []byte("ABCD-1!")
	e2Data := []byte("-1!-2!")

	arcBytes := buildRAR5Archive(t, true, "", "", []rarTestEntry{
		{name: "001.txt", data: e0Data, compressed: true, rawData: compressRAR5Literals(e0Data), solid: false},
		{name: "002.txt", data: e1Data, compressed: true, rawData: compressRAR5SolidCopy(4, 4, []byte("-1!")), solid: true},
		{name: "003.txt", data: e2Data, compressed: true, rawData: compressRAR5SolidCopy(3, 3, []byte("-2!")), solid: true},
	})

	a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
	require.NoError(t, err)
	defer a.Close()

	e0, err := a.Entry("001.txt")
	require.NoError(t, err)
	e1, err := a.Entry("002.txt")
	require.NoError(t, err)
	e2, err := a.Entry("003.txt")
	require.NoError(t, err)

	// Forward sequential reads (CBR page-turn pattern).
	d0, err := e0.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, e0Data, d0)

	d1, err := e1.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, e1Data, d1)

	d2, err := e2.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, e2Data, d2)

	// Out-of-order / backwards read rewinds cleanly.
	d1Again, err := e1.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, e1Data, d1Again)

	// Sequential partial range reads on the same solid entry.
	p1, err := e2.Read(0, 2)
	require.NoError(t, err)
	assert.Equal(t, e2Data[:3], p1)

	p2, err := e2.Read(3, 5)
	require.NoError(t, err)
	assert.Equal(t, e2Data[3:6], p2)

	// Backwards range read on the same solid entry rewinds cleanly.
	var sb bytes.Buffer
	n, err := e2.Stream(&sb, 1, 4)
	require.NoError(t, err)
	assert.EqualValues(t, 4, n)
	assert.Equal(t, e2Data[1:5], sb.Bytes())

	// Raw compressed access is rejected on solid entries.
	_, err = e1.ReadCompressed()
	assert.Error(t, err)
	_, err = e1.StreamCompressed(io.Discard)
	assert.Error(t, err)

	// Concurrent reads on solid entries must be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got2, err := e2.Read(0, 0)
			assert.NoError(t, err)
			assert.Equal(t, e2Data, got2)

			got1, err := e1.Read(0, 0)
			assert.NoError(t, err)
			assert.Equal(t, e1Data, got1)
		}()
	}
	wg.Wait()
}

func TestRAR5EncryptedArchives(t *testing.T) {
	payload := []byte("top-secret-comic-page-data")

	t.Run("encrypted file entries", func(t *testing.T) {
		arcBytes := buildRAR5Archive(t, false, "", "secret", []rarTestEntry{
			{name: "page1.txt", data: payload, encrypted: true},
		})

		// Without password: opens metadata, fails reading entry.
		aNoPw, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
		require.NoError(t, err)
		defer aNoPw.Close()
		e, err := aNoPw.Entry("page1.txt")
		require.NoError(t, err)
		_, err = e.Read(0, 0)
		assert.ErrorIs(t, err, rardecode.ErrArchivedFileEncrypted)

		// Wrong password fails.
		aBadPw, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "wrong")
		require.NoError(t, err)
		defer aBadPw.Close()
		eBad, err := aBadPw.Entry("page1.txt")
		require.NoError(t, err)
		_, err = eBad.Read(0, 0)
		assert.Error(t, err)

		// Correct password succeeds.
		aOk, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "secret")
		require.NoError(t, err)
		defer aOk.Close()
		eOk, err := aOk.Entry("page1.txt")
		require.NoError(t, err)
		got, err := eOk.Read(0, 0)
		require.NoError(t, err)
		assert.Equal(t, payload, got)
	})

	t.Run("encrypted headers", func(t *testing.T) {
		arcBytes := buildRAR5Archive(t, false, "headerpass", "", []rarTestEntry{
			{name: "hidden.txt", data: payload, encrypted: true},
		})

		// Without password: Open itself fails.
		_, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
		assert.ErrorIs(t, err, rardecode.ErrArchiveEncrypted)

		// Correct password: opens and decrypts (falling back cleanly without header scanner).
		aOk, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "headerpass")
		require.NoError(t, err)
		defer aOk.Close()
		eOk, err := aOk.Entry("hidden.txt")
		require.NoError(t, err)
		got, err := eOk.Read(0, 0)
		require.NoError(t, err)
		assert.Equal(t, payload, got)
	})
}

func TestRAR4NamesSanitizationAndSecurity(t *testing.T) {
	// RAR4 archive with CP437 non-UTF8 name, climbing path, directory, symlink, and backslash separator.
	rawCP437 := "OEBPS/Caf\x82.xhtml"
	arcBytes := buildRAR4Archive(t, []rarTestEntry{
		{name: "dir/", isDir: true},
		{name: "/001.png", data: []byte("page1")},
		{name: "../../escape.txt", data: []byte("escaped")},
		{name: "sub\\win.txt", data: []byte("windows")},
		{name: rawCP437, data: []byte("<html/>"), nonUTF8: true},
		{name: "sym.txt", data: []byte("target"), isSymlink: true},
	})

	a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
	require.NoError(t, err)
	defer a.Close()

	// Climbing names are cleaned to safe relative paths.
	e1, err := a.Entry("001.png")
	require.NoError(t, err)
	d1, err := e1.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("page1"), d1)

	eEsc, err := a.Entry("escape.txt")
	require.NoError(t, err)
	dEsc, err := eEsc.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("escaped"), dEsc)

	// Backslashes normalized to forward slashes.
	eWin, err := a.Entry("sub/win.txt")
	require.NoError(t, err)
	dWin, err := eWin.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("windows"), dWin)

	// CP437 non-UTF8 name decoded to UTF-8 and also reachable via raw spelling.
	eCP, err := a.Entry("OEBPS/Café.xhtml")
	require.NoError(t, err)
	eCPRaw, err := a.Entry(rawCP437)
	require.NoError(t, err)
	assert.Same(t, eCP, eCPRaw)
	dCP, err := eCP.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("<html/>"), dCP)

	// Directories and symlinks excluded.
	_, err = a.Entry("dir")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	_, err = a.Entry("sym.txt")
	assert.ErrorIs(t, err, fs.ErrNotExist)

	// Custom DecodeName option works on RAR4 non-Unicode entries.
	factory := NewArchiveFactoryWithArchiveOptions(ArchiveOptions{
		RAR: RAROptions{
			DecodeName: func(name string) string {
				return "decoded/" + name
			},
		},
	})
	aDec, err := factory.OpenBytes(t.Context(), arcBytes, "")
	require.NoError(t, err)
	defer aDec.Close()
	_, err = aDec.Entry("decoded/OEBPS/Café.xhtml")
	require.NoError(t, err)
}

func TestRARChecksumTruncationAndDictionaryLimit(t *testing.T) {
	t.Run("bad CRC fails on whole Read and Stream", func(t *testing.T) {
		payload := []byte("verify-rar-checksum")
		badCRC := crc32.ChecksumIEEE(payload) + 1
		arcBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
			{name: "bad_stored.bin", data: payload, crc32Override: &badCRC},
			{name: "bad_comp.bin", data: payload, compressed: true, rawData: compressRAR5Literals(payload), crc32Override: &badCRC},
		})
		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
		require.NoError(t, err)
		defer a.Close()

		for _, name := range []string{"bad_stored.bin", "bad_comp.bin"} {
			e, err := a.Entry(name)
			require.NoError(t, err)
			_, err = e.Read(0, 0)
			assert.ErrorIs(t, err, rardecode.ErrBadFileChecksum, name)
			_, err = e.Read(0, math.MaxInt64)
			assert.ErrorIs(t, err, rardecode.ErrBadFileChecksum, name)
			_, err = e.Stream(io.Discard, 0, 0)
			assert.ErrorIs(t, err, rardecode.ErrBadFileChecksum, name)
		}
	})

	t.Run("forged unpacked size on stored entry rejected without OOM", func(t *testing.T) {
		payload := []byte("tiny")
		huge := int64(0x7ffffff0)
		arcBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
			{name: "forged.bin", data: payload, unpackedSize: &huge},
		})
		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
		require.NoError(t, err)
		defer a.Close()
		e, err := a.Entry("forged.bin")
		require.NoError(t, err)
		assert.Less(t, allocated(func() {
			_, err := e.Read(0, 0)
			assert.Error(t, err)
			_, err = e.Stream(io.Discard, 0, 0)
			assert.Error(t, err)
		}), uint64(1<<20))
	})

	t.Run("dictionary size limit blocks OOM bomb", func(t *testing.T) {
		// RAR5 dictionary size = 128 KiB << dictSizeBits.
		// dictSizeBits=12 => 512 MiB dictionary, exceeding DefaultRARMaxDictionarySize (128 MiB).
		// Note: rardecode clamps non-solid winSize to UnPackedSize, so declare UnPackedSize = 512 MiB.
		payload := compressRAR5Literals([]byte("bomb"))
		hugeUnp := int64(512 << 20)
		arcBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
			{name: "bomb.bin", data: []byte("bomb"), compressed: true, rawData: payload, unpackedSize: &hugeUnp, dictSizeBits: 12},
		})
		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), arcBytes, "")
		require.NoError(t, err)
		defer a.Close()
		e, err := a.Entry("bomb.bin")
		require.NoError(t, err)
		_, err = e.Read(0, 0)
		assert.ErrorIs(t, err, rardecode.ErrDictionaryTooLarge)
	})
}

func TestRARStreamsFromTheArchiveOpenedAndWalkEntries(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "book.cbr")
	orig := bytes.Repeat([]byte("A"), 1000)
	repl := bytes.Repeat([]byte("B"), 1000)

	require.NoError(t, os.WriteFile(p, buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "page1.bin", data: orig},
		{name: "page2.bin", data: []byte("two")},
	}), 0o600))

	u, err := url.FromFilepath(p)
	require.NoError(t, err)
	a, err := DefaultArchiveFactory{}.Open(t.Context(), u, "")
	require.NoError(t, err)
	defer a.Close()

	e1, err := a.Entry("page1.bin")
	require.NoError(t, err)
	assert.True(t, e1.(StableEntry).Stable())

	// Atomically replace the archive on disk; reads must still come from the
	// originally opened inode.
	replacement := filepath.Join(dir, "replacement.cbr")
	require.NoError(t, os.WriteFile(replacement, buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "page1.bin", data: repl},
	}), 0o600))
	require.NoError(t, os.Rename(replacement, p))

	var buf bytes.Buffer
	_, err = e1.Stream(&buf, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, orig, buf.Bytes())

	buf.Reset()
	_, err = e1.Stream(&buf, 10, 109)
	require.NoError(t, err)
	assert.Equal(t, orig[10:110], buf.Bytes())

	// WalkEntries supports fs.SkipAll and context cancellation.
	walker := a.(EntriesWalker)
	var seen int
	err = walker.WalkEntries(t.Context(), func(Entry) error {
		seen++
		return fs.SkipAll
	})
	require.NoError(t, err)
	assert.Equal(t, 1, seen)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = walker.WalkEntries(ctx, func(Entry) error { return nil })
	assert.ErrorIs(t, err, context.Canceled)
}

func TestRemoteRARAndZeroExtraZIPRequests(t *testing.T) {
	// 1. Verify remote ZIP incurs zero extra requests through openRemoteArchive.
	zipBytes, _ := buildRemoteTestZIP(t, 2<<20)
	zipSrc := &countingRemoteReader{data: zipBytes}
	za, err := openRemoteArchive(t.Context(), zipSrc, RemoteArchiveConfig{
		Timeout:             time.Second,
		CacheAllThreshold:   1, // disable CacheAll
		CacheSizeThreshold:  1 << 20,
		CacheCountThreshold: 32,
	}, "", nil, nil)
	require.NoError(t, err)
	defer za.Close()
	assert.Equal(t, 1, len(zipSrc.reads), "remote ZIP open must still use a single tail request")

	// 2. Large remote RAR (> CacheAllThreshold) with stored and compressed entries.
	bigStored := make([]byte, 2<<20)
	for i := range bigStored {
		bigStored[i] = byte((i * 13) % 251)
	}
	compData := bytes.Repeat([]byte("Z"), 800)
	compRaw := compressRAR5RepeatedByte('Z', 800)

	rarBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "big.bin", data: bigStored},
		{name: "comp.txt", data: compData, compressed: true, rawData: compRaw},
	})
	rarSrc := &countingRemoteReader{data: rarBytes}
	ra, err := openRemoteArchive(t.Context(), rarSrc, RemoteArchiveConfig{
		Timeout:             time.Second,
		CacheAllThreshold:   1, // force ranged mode
		CacheSizeThreshold:  1 << 20,
		CacheCountThreshold: 32,
	}, "", nil, nil)
	require.NoError(t, err)
	defer ra.Close()
	assert.True(t, IsRAR(ra))

	// Opening should NOT have downloaded the 2 MiB stored payload.
	assert.Less(t, rarSrc.totalConsumed(), int64(512<<10), "opening remote RAR should skip packed payloads")

	// Ranged read on the 2 MiB stored entry should transfer only the requested slice.
	rarSrc.reset()
	be, err := ra.Entry("big.bin")
	require.NoError(t, err)
	slice, err := be.Read(1<<20, (1<<20)+4095)
	require.NoError(t, err)
	assert.Equal(t, bigStored[1<<20:(1<<20)+4096], slice)
	assert.Less(t, rarSrc.totalConsumed(), int64(128<<10), "ranged read on remote stored RAR entry should stay bounded")

	// Reading compressed entry succeeds.
	ce, err := ra.Entry("comp.txt")
	require.NoError(t, err)
	gotComp, err := ce.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, compData, gotComp)

	// 3. Small remote RAR (<= CacheAllThreshold) uses a single full GET.
	smallRAR := buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "hello.txt", data: []byte("small-remote-rar")},
	})
	smallSrc := &countingRemoteReader{data: smallRAR}
	sa, err := openRemoteArchive(t.Context(), smallSrc, RemoteArchiveConfig{
		Timeout:           time.Second,
		CacheAllThreshold: 1 << 20,
	}, "", nil, nil)
	require.NoError(t, err)
	defer sa.Close()
	assert.Equal(t, 1, len(smallSrc.reads))
	he, err := sa.Entry("hello.txt")
	require.NoError(t, err)
	hd, err := he.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("small-remote-rar"), hd)

	// 4. Remote password-protected RAR (> CacheAllThreshold) opens via HTTPArchiveFactory (in-memory RoundTripper).
	encRAR := buildRAR5Archive(t, false, "rempass", "", []rarTestEntry{
		{name: "secret.txt", data: []byte("remote-secret"), encrypted: true},
	})
	client := newMemoryRangeClient(encRAR, -1, nil)
	httpFactory := NewHTTPArchiveFactoryWithArchiveOptions(client, RemoteArchiveConfig{
		Timeout:           time.Second,
		CacheAllThreshold: 1,
	}, ArchiveOptions{})
	u, err := url.AbsoluteURLFromString("http://example.test/secret.cbr")
	require.NoError(t, err)
	ea, err := httpFactory.Open(t.Context(), u, "rempass")
	require.NoError(t, err)
	defer ea.Close()
	se, err := ea.Entry("secret.txt")
	require.NoError(t, err)
	sd, err := se.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("remote-secret"), sd)
}

func TestHTTPArchiveFactoryServesRAR(t *testing.T) {
	rarBytes := buildRAR5Archive(t, false, "", "", []rarTestEntry{
		{name: "page1.txt", data: []byte("page-one-content")},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "book.cbr", time.Time{}, bytes.NewReader(rarBytes))
	}))
	defer srv.Close()

	u, err := url.AbsoluteURLFromString(srv.URL + "/book.cbr")
	require.NoError(t, err)
	factory := NewHTTPArchiveFactory(srv.Client(), RemoteArchiveConfig{CacheAllThreshold: 1})
	a, err := factory.Open(t.Context(), u, "")
	require.NoError(t, err)
	defer a.Close()

	e, err := a.Entry("page1.txt")
	require.NoError(t, err)
	got, err := e.Read(0, 0)
	require.NoError(t, err)
	assert.Equal(t, []byte("page-one-content"), got)
}
