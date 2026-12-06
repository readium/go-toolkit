package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"hash"
	"hash/crc32"
	"io"

	"github.com/pkg/errors"
)

const (
	// zipFlagStrongEncrypted is general-purpose bit 6 (PKWARE Strong Encryption).
	zipFlagStrongEncrypted = 0x40

	// zipMethodWinZipAES is compression method 99 (WinZip AE-x AES encryption).
	zipMethodWinZipAES = 99

	// zipExtraWinZipAES is the WinZip AES extra field header ID (0x9901).
	zipExtraWinZipAES = 0x9901

	zipCryptoHeaderLen = 12
	winZipAESAuthLen   = 10
	winZipAESVerifyLen = 2
	winZipAESPBKDF2It  = 1000
)

// ErrBadPassword is returned when an archive password fails verification.
var ErrBadPassword = errors.New("archive: incorrect password")

type winZipAESInfo struct {
	version      uint16 // 1 = AE-1, 2 = AE-2
	strength     byte   // 1 = AES-128, 2 = AES-192, 3 = AES-256
	actualMethod uint16
	keyLen       int
	saltLen      int
}

func (a winZipAESInfo) overhead() uint64 {
	return uint64(a.saltLen + winZipAESVerifyLen + winZipAESAuthLen)
}

// parseWinZipAESExtra parses the 0x9901 WinZip AE-x extra field from extra.
func parseWinZipAESExtra(extra []byte) (winZipAESInfo, error) {
	b := extra
	for len(b) >= 4 {
		id := binary.LittleEndian.Uint16(b[0:2])
		sz := int(binary.LittleEndian.Uint16(b[2:4]))
		b = b[4:]
		if sz > len(b) {
			break
		}
		field := b[:sz]
		b = b[sz:]
		if id != zipExtraWinZipAES {
			continue
		}
		if sz < 7 {
			return winZipAESInfo{}, errors.Wrap(zip.ErrFormat, "truncated WinZip AES extra field")
		}
		ver := binary.LittleEndian.Uint16(field[0:2])
		if field[2] != 'A' || field[3] != 'E' {
			return winZipAESInfo{}, errors.Wrap(zip.ErrAlgorithm, "unknown WinZip AES vendor ID")
		}
		if ver != 1 && ver != 2 {
			return winZipAESInfo{}, errors.Wrapf(zip.ErrAlgorithm, "unsupported WinZip AES version AE-%d", ver)
		}
		strength := field[4]
		var keyLen, saltLen int
		switch strength {
		case 1:
			keyLen, saltLen = 16, 8 // AES-128
		case 2:
			keyLen, saltLen = 24, 12 // AES-192
		case 3:
			keyLen, saltLen = 32, 16 // AES-256
		default:
			return winZipAESInfo{}, errors.Wrapf(zip.ErrAlgorithm, "unsupported WinZip AES strength %d", strength)
		}
		return winZipAESInfo{
			version:      ver,
			strength:     strength,
			actualMethod: binary.LittleEndian.Uint16(field[5:7]),
			keyLen:       keyLen,
			saltLen:      saltLen,
		}, nil
	}
	return winZipAESInfo{}, errors.Wrap(zip.ErrFormat, "missing WinZip AES extra field (0x9901)")
}

// --- Traditional PKWARE ZipCrypto (APPNOTE 6.1) ---

type zipCryptoState struct {
	keys [3]uint32
}

func newZipCryptoState(password string) zipCryptoState {
	s := zipCryptoState{
		keys: [3]uint32{0x12345678, 0x23456789, 0x34567890},
	}
	for i := 0; i < len(password); i++ {
		s.updateKeys(password[i])
	}
	return s
}

func (s *zipCryptoState) updateKeys(b byte) {
	s.keys[0] = zipCryptoCRC32(s.keys[0], b)
	s.keys[1] = (s.keys[1]+(s.keys[0]&0xff))*134775813 + 1
	s.keys[2] = zipCryptoCRC32(s.keys[2], byte(s.keys[1]>>24))
}

func zipCryptoCRC32(crc uint32, b byte) uint32 {
	return crc32.IEEETable[byte(crc)^b] ^ (crc >> 8)
}

func (s *zipCryptoState) decryptByte() byte {
	temp := uint16(s.keys[2] | 2)
	return byte((temp * (temp ^ 1)) >> 8)
}

func (s *zipCryptoState) decrypt(buf []byte) {
	for i, c := range buf {
		p := c ^ s.decryptByte()
		s.updateKeys(p)
		buf[i] = p
	}
}

type zipCryptoReader struct {
	r     io.Reader
	state zipCryptoState
}

func newZipCryptoReader(raw io.Reader, f *zip.File, password string) (io.Reader, error) {
	if f.CompressedSize64 < zipCryptoHeaderLen {
		return nil, errors.Wrapf(zip.ErrFormat, "%s: truncated ZipCrypto header", f.Name)
	}
	var hdr [zipCryptoHeaderLen]byte
	if _, err := io.ReadFull(raw, hdr[:]); err != nil {
		return nil, err
	}
	state := newZipCryptoState(password)
	state.decrypt(hdr[:])

	var expected byte
	if f.Flags&zipFlagDataDescriptor != 0 {
		// APPNOTE 6.1.5: with a data descriptor, the check byte is the high
		// byte of the raw MS-DOS modification time field.
		expected = byte(f.ModifiedTime >> 8) //nolint:staticcheck // SA1019: ZipCrypto requires the raw MS-DOS ModifiedTime header field
	} else {
		expected = byte(f.CRC32 >> 24)
	}
	if hdr[zipCryptoHeaderLen-1] != expected {
		return nil, errors.Wrapf(ErrBadPassword, "%s", f.Name)
	}

	payloadLen := int64(f.CompressedSize64 - zipCryptoHeaderLen)
	return &zipCryptoReader{
		r:     io.LimitReader(raw, payloadLen),
		state: state,
	}, nil
}

func (r *zipCryptoReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.state.decrypt(p[:n])
	}
	return n, err
}

// --- WinZip AES (AE-1 and AE-2: AES-128, AES-192, AES-256) ---

// winZipAESReader streams AES-CTR (little-endian counter starting at 1)
// decryption while computing HMAC-SHA1-80 over the ciphertext.
type winZipAESReader struct {
	raw        io.Reader
	remaining  uint64
	block      cipher.Block
	counter    [aes.BlockSize]byte
	keystream  [aes.BlockSize]byte
	ksPos      int
	mac        hash.Hash
	authDone   bool
	authErr    error
	fileName   string
}

func newWinZipAESReader(raw io.Reader, f *zip.File, info winZipAESInfo, password string) (*winZipAESReader, error) {
	overhead := info.overhead()
	if f.CompressedSize64 < overhead {
		return nil, errors.Wrapf(zip.ErrFormat, "%s: truncated WinZip AES stream", f.Name)
	}

	saltAndVerify := make([]byte, info.saltLen+winZipAESVerifyLen)
	if _, err := io.ReadFull(raw, saltAndVerify); err != nil {
		return nil, err
	}
	salt := saltAndVerify[:info.saltLen]
	pwVerify := saltAndVerify[info.saltLen:]

	derived, err := pbkdf2.Key(sha1.New, password, salt, winZipAESPBKDF2It, 2*info.keyLen+winZipAESVerifyLen)
	if err != nil {
		return nil, err
	}
	encKey := derived[:info.keyLen]
	macKey := derived[info.keyLen : 2*info.keyLen]
	wantVerify := derived[2*info.keyLen:]

	if subtle.ConstantTimeCompare(pwVerify, wantVerify) != 1 {
		return nil, errors.Wrapf(ErrBadPassword, "%s", f.Name)
	}

	blk, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}

	r := &winZipAESReader{
		raw:       raw,
		remaining: f.CompressedSize64 - overhead,
		block:     blk,
		ksPos:     aes.BlockSize, // forces first counter block generation on read
		mac:       hmac.New(sha1.New, macKey),
		fileName:  f.Name,
	}
	return r, nil
}

func (r *winZipAESReader) nextKeystreamBlock() {
	// WinZip AES-CTR uses a 128-bit little-endian counter starting at 1.
	for i := 0; i < aes.BlockSize; i++ {
		r.counter[i]++
		if r.counter[i] != 0 {
			break
		}
	}
	r.block.Encrypt(r.keystream[:], r.counter[:])
	r.ksPos = 0
}

func (r *winZipAESReader) verifyAuth() error {
	if r.authDone {
		return r.authErr
	}
	// Drain any remaining unread ciphertext so the MAC covers the full payload
	// (e.g. when a decompressor stops at its BFINAL marker before raw EOF).
	if r.remaining > 0 {
		var drain [4096]byte
		for r.remaining > 0 {
			want := min(r.remaining, uint64(len(drain)))
			n, err := io.ReadFull(r.raw, drain[:want])
			if n > 0 {
				_, _ = r.mac.Write(drain[:n])
				r.remaining -= uint64(n)
			}
			if err != nil {
				r.authDone = true
				if err == io.EOF {
					err = io.ErrUnexpectedEOF
				}
				r.authErr = err
				return err
			}
		}
	}

	var gotAuth [winZipAESAuthLen]byte
	if _, err := io.ReadFull(r.raw, gotAuth[:]); err != nil {
		r.authDone = true
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		r.authErr = err
		return err
	}
	r.authDone = true

	wantAuth := r.mac.Sum(nil)[:winZipAESAuthLen]
	if subtle.ConstantTimeCompare(gotAuth[:], wantAuth) != 1 {
		r.authErr = errors.Wrapf(zip.ErrChecksum, "%s: WinZip AES authentication failed", r.fileName)
		return r.authErr
	}
	return nil
}

func (r *winZipAESReader) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		if err := r.verifyAuth(); err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if uint64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.raw.Read(p)
	if n > 0 {
		_, _ = r.mac.Write(p[:n])
		r.remaining -= uint64(n)
		for i := 0; i < n; i++ {
			if r.ksPos == aes.BlockSize {
				r.nextKeystreamBlock()
			}
			p[i] ^= r.keystream[r.ksPos]
			r.ksPos++
		}
	}
	if err == io.EOF && r.remaining > 0 {
		return n, io.ErrUnexpectedEOF
	}
	if r.remaining == 0 && (err == nil || err == io.EOF) {
		if verr := r.verifyAuth(); verr != nil {
			return n, verr
		}
		if err == io.EOF {
			return n, io.EOF
		}
	}
	return n, err
}

// authOnEOFReader wraps a decompressed stream so that when it reaches io.EOF,
// verifyAuth is invoked before returning io.EOF. This guarantees WinZip AES
// HMAC-SHA1-80 verification runs even when a decompressor (such as flate)
// stops reading before exhausting the underlying winZipAESReader.
type authOnEOFReader struct {
	rc     io.ReadCloser
	verify func() error
	done   bool
	err    error
}

func (r *authOnEOFReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	n, err := r.rc.Read(p)
	if err == io.EOF {
		r.done = true
		if r.verify != nil {
			if verr := r.verify(); verr != nil {
				r.err = verr
				return n, verr
			}
		}
		r.err = io.EOF
		return n, io.EOF
	}
	return n, err
}

func (r *authOnEOFReader) Close() error {
	return r.rc.Close()
}

// openEncryptedEntry decrypts and decompresses an encrypted ZIP entry using
// password. It returns the plaintext stream and whether standard CRC32 should
// be verified on whole reads (true for ZipCrypto and WinZip AE-1, false for
// WinZip AE-2 which authenticates via HMAC-SHA1-80 and sets CRC32 to 0).
func (e *gozipArchiveEntry) openEncrypted() (rc io.ReadCloser, checkCRC bool, err error) {
	f := e.file
	raw, err := f.OpenRaw()
	if err != nil {
		return nil, false, err
	}

	// Minimize network round-trips for remote encrypted entries by buffering
	// raw ciphertext before decryption.
	if e.minimizeReads {
		if f.CompressedSize64 <= streamCopyBufferSize {
			rawBytes, rerr := readWhole(raw, f.CompressedSize64)
			if rerr != nil {
				return nil, false, rerr
			}
			raw = bytes.NewReader(rawBytes)
		} else {
			raw = bufio.NewReaderSize(raw, streamCopyBufferSize)
		}
	}

	var plaintext io.Reader
	var actualMethod uint16
	var verifyAuth func() error

	if f.Method == zipMethodWinZipAES {
		info, perr := parseWinZipAESExtra(f.Extra)
		if perr != nil {
			return nil, false, perr
		}
		aesRdr, aerr := newWinZipAESReader(raw, f, info, e.password)
		if aerr != nil {
			return nil, false, aerr
		}
		plaintext = aesRdr
		actualMethod = info.actualMethod
		verifyAuth = aesRdr.verifyAuth
		checkCRC = info.version == 1 // AE-1 verifies CRC32; AE-2 sets CRC32 to 0
	} else {
		zcRdr, zerr := newZipCryptoReader(raw, f, e.password)
		if zerr != nil {
			return nil, false, zerr
		}
		plaintext = zcRdr
		actualMethod = f.Method
		checkCRC = true
	}

	decomp, derr := e.decompressStream(plaintext, actualMethod)
	if derr != nil {
		return nil, false, derr
	}
	if verifyAuth != nil {
		return &authOnEOFReader{rc: decomp, verify: verifyAuth}, checkCRC, nil
	}
	return decomp, checkCRC, nil
}

func (e *gozipArchiveEntry) decompressStream(r io.Reader, method uint16) (io.ReadCloser, error) {
	if e.decompressors != nil {
		if d, ok := e.decompressors[method]; ok && d != nil {
			return d(r), nil
		}
	}
	switch method {
	case zip.Store:
		return io.NopCloser(r), nil
	case zip.Deflate:
		return flate.NewReader(r), nil
	default:
		return nil, errors.Wrapf(zip.ErrAlgorithm, "%s: unsupported compression method %d", e.file.Name, method)
	}
}
