package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encryptZipCrypto(password string, plaintext []byte, checkByte byte) []byte {
	state := newZipCryptoState(password)
	out := make([]byte, zipCryptoHeaderLen+len(plaintext))
	// Deterministic 11-byte nonce + check byte.
	for i := 0; i < zipCryptoHeaderLen-1; i++ {
		out[i] = byte(0x31 + i)
	}
	out[zipCryptoHeaderLen-1] = checkByte
	copy(out[zipCryptoHeaderLen:], plaintext)

	for i, p := range out {
		c := p ^ state.decryptByte()
		state.updateKeys(p)
		out[i] = c
	}
	return out
}

func encryptWinZipAES(t *testing.T, password string, strength byte, plaintext []byte) []byte {
	t.Helper()
	var keyLen, saltLen int
	switch strength {
	case 1:
		keyLen, saltLen = 16, 8
	case 2:
		keyLen, saltLen = 24, 12
	case 3:
		keyLen, saltLen = 32, 16
	default:
		t.Fatalf("invalid strength %d", strength)
	}
	salt := make([]byte, saltLen)
	for i := range salt {
		salt[i] = byte(0xa0 + i)
	}
	derived, err := pbkdf2.Key(sha1.New, password, salt, winZipAESPBKDF2It, 2*keyLen+winZipAESVerifyLen)
	require.NoError(t, err)
	encKey := derived[:keyLen]
	macKey := derived[keyLen : 2*keyLen]
	pwVerify := derived[2*keyLen:]

	blk, err := aes.NewCipher(encKey)
	require.NoError(t, err)

	ciphertext := bytes.Clone(plaintext)
	var counter, keystream [aes.BlockSize]byte
	ksPos := aes.BlockSize
	for i := range ciphertext {
		if ksPos == aes.BlockSize {
			for j := 0; j < aes.BlockSize; j++ {
				counter[j]++
				if counter[j] != 0 {
					break
				}
			}
			blk.Encrypt(keystream[:], counter[:])
			ksPos = 0
		}
		ciphertext[i] ^= keystream[ksPos]
		ksPos++
	}

	mac := hmac.New(sha1.New, macKey)
	_, _ = mac.Write(ciphertext)
	auth := mac.Sum(nil)[:winZipAESAuthLen]

	out := make([]byte, 0, len(salt)+len(pwVerify)+len(ciphertext)+len(auth))
	out = append(out, salt...)
	out = append(out, pwVerify...)
	out = append(out, ciphertext...)
	out = append(out, auth...)
	return out
}

func makeWinZipAESExtra(version uint16, strength byte, actualMethod uint16) []byte {
	var extra [11]byte
	binary.LittleEndian.PutUint16(extra[0:2], zipExtraWinZipAES)
	binary.LittleEndian.PutUint16(extra[2:4], 7)
	binary.LittleEndian.PutUint16(extra[4:6], version)
	extra[6] = 'A'
	extra[7] = 'E'
	extra[8] = strength
	binary.LittleEndian.PutUint16(extra[9:11], actualMethod)
	return extra[:]
}

func deflateBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	require.NoError(t, err)
	_, err = fw.Write(data)
	require.NoError(t, err)
	require.NoError(t, fw.Close())
	return buf.Bytes()
}

func TestZIPZipCryptoDecryption(t *testing.T) {
	const password = "zip-secret-password"
	storedContent := []byte("hello traditional zipcrypto stored entry!")
	deflateContent := bytes.Repeat([]byte("zipcrypto-deflated-payload-"), 64)
	deflatedRaw := deflateBytes(t, deflateContent)
	ddContent := []byte("zipcrypto with data descriptor check byte")
	customContent := []byte("zipcrypto with custom decompressor")
	const customMethod = 93

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// 1. Stored ZipCrypto
	storedEnc := encryptZipCrypto(password, storedContent, byte(crc32.ChecksumIEEE(storedContent)>>24))
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "stored.txt",
		Method:             zip.Store,
		Flags:              zipFlagEncrypted,
		CRC32:              crc32.ChecksumIEEE(storedContent),
		CompressedSize64:   uint64(len(storedEnc)),
		UncompressedSize64: uint64(len(storedContent)),
	})
	require.NoError(t, err)
	_, err = w.Write(storedEnc)
	require.NoError(t, err)

	// 2. Deflated ZipCrypto
	defEnc := encryptZipCrypto(password, deflatedRaw, byte(crc32.ChecksumIEEE(deflateContent)>>24))
	w, err = zw.CreateRaw(&zip.FileHeader{
		Name:               "deflated.txt",
		Method:             zip.Deflate,
		Flags:              zipFlagEncrypted,
		CRC32:              crc32.ChecksumIEEE(deflateContent),
		CompressedSize64:   uint64(len(defEnc)),
		UncompressedSize64: uint64(len(deflateContent)),
	})
	require.NoError(t, err)
	_, err = w.Write(defEnc)
	require.NoError(t, err)

	// 3. ZipCrypto with Data Descriptor flag (check byte = ModifiedTime >> 8)
	modTime := time.Date(2026, 6, 15, 14, 30, 12, 0, time.UTC)
	dosTime := uint16(modTime.Hour()<<11 | modTime.Minute()<<5 | modTime.Second()/2)
	ddHdr := &zip.FileHeader{
		Name:               "datadesc.txt",
		Method:             zip.Store,
		Flags:              zipFlagEncrypted | zipFlagDataDescriptor,
		Modified:           modTime,
		ModifiedTime:       dosTime, //nolint:staticcheck // SA1019: CreateRaw writes ModifiedTime verbatim
		CRC32:              crc32.ChecksumIEEE(ddContent),
		UncompressedSize64: uint64(len(ddContent)),
	}
	ddEnc := encryptZipCrypto(password, ddContent, byte(dosTime>>8))
	ddHdr.CompressedSize64 = uint64(len(ddEnc))
	w, err = zw.CreateRaw(ddHdr)
	require.NoError(t, err)
	_, err = w.Write(ddEnc)
	require.NoError(t, err)

	// 4. ZipCrypto with custom decompressor
	custEnc := encryptZipCrypto(password, customContent, byte(crc32.ChecksumIEEE(customContent)>>24))
	w, err = zw.CreateRaw(&zip.FileHeader{
		Name:               "custom.dat",
		Method:             customMethod,
		Flags:              zipFlagEncrypted,
		CRC32:              crc32.ChecksumIEEE(customContent),
		CompressedSize64:   uint64(len(custEnc)),
		UncompressedSize64: uint64(len(customContent)),
	})
	require.NoError(t, err)
	_, err = w.Write(custEnc)
	require.NoError(t, err)

	require.NoError(t, zw.Close())
	zipBytes := buf.Bytes()

	factory := NewArchiveFactoryWithOptions(ZIPOptions{
		Decompressors: map[uint16]zip.Decompressor{
			customMethod: io.NopCloser,
		},
	})

	openers := map[string]func(t *testing.T, pw string) Archive{
		"bytes": func(t *testing.T, pw string) Archive {
			a, err := factory.OpenBytes(t.Context(), zipBytes, pw)
			require.NoError(t, err)
			return a
		},
		"file": func(t *testing.T, pw string) Archive {
			p := filepath.Join(t.TempDir(), "enc.zip")
			require.NoError(t, os.WriteFile(p, zipBytes, 0o600))
			u, err := url.FromFilepath(p)
			require.NoError(t, err)
			a, err := factory.Open(t.Context(), u, pw)
			require.NoError(t, err)
			return a
		},
		"reader": func(t *testing.T, pw string) Archive {
			a, err := factory.OpenReader(t.Context(), bytesReaderAtCloser{bytes.NewReader(zipBytes)}, int64(len(zipBytes)), pw, true)
			require.NoError(t, err)
			return a
		},
	}

	for mode, open := range openers {
		t.Run(mode, func(t *testing.T) {
			// Correct password
			a := open(t, password)
			defer a.Close()

			for name, want := range map[string][]byte{
				"stored.txt":   storedContent,
				"deflated.txt": deflateContent,
				"datadesc.txt": ddContent,
				"custom.dat":   customContent,
			} {
				e, err := a.Entry(name)
				require.NoError(t, err)
				assert.False(t, e.CompressedAs(CompressionMethodStore), name)
				assert.False(t, e.CompressedAs(CompressionMethodDeflate), name)

				got, err := e.Read(0, 0)
				require.NoError(t, err, name)
				assert.Equal(t, want, got, name)

				gotRange, err := e.Read(4, 15)
				require.NoError(t, err, name)
				assert.Equal(t, want[4:16], gotRange, name)

				var sb bytes.Buffer
				n, err := e.Stream(&sb, 0, 0)
				require.NoError(t, err, name)
				assert.EqualValues(t, len(want), n, name)
				assert.Equal(t, want, sb.Bytes(), name)

				sb.Reset()
				n, err = e.Stream(&sb, 4, 15)
				require.NoError(t, err, name)
				assert.EqualValues(t, 12, n, name)
				assert.Equal(t, want[4:16], sb.Bytes(), name)

				// Raw compressed access must be refused for encrypted entries.
				_, err = e.ReadCompressed()
				assert.ErrorIs(t, err, zip.ErrAlgorithm, name)
				_, err = e.StreamCompressed(io.Discard)
				assert.ErrorIs(t, err, zip.ErrAlgorithm, name)
				_, err = e.ReadCompressedGzip()
				assert.Error(t, err, name)
				_, err = e.StreamCompressedGzip(io.Discard)
				assert.Error(t, err, name)
			}

			// Missing password returns zip.ErrAlgorithm
			aNoPw := open(t, "")
			defer aNoPw.Close()
			eNoPw, err := aNoPw.Entry("stored.txt")
			require.NoError(t, err)
			_, err = eNoPw.Read(0, 0)
			assert.ErrorIs(t, err, zip.ErrAlgorithm)

			// Wrong password fails with ErrBadPassword (or checksum error on 1/256 check-byte match)
			aBadPw := open(t, "wrong-password")
			defer aBadPw.Close()
			eBadPw, err := aBadPw.Entry("stored.txt")
			require.NoError(t, err)
			_, err = eBadPw.Read(0, 0)
			assert.ErrorIs(t, err, ErrBadPassword)
		})
	}
}

func TestZIPWinZipAESDecryptionMatrix(t *testing.T) {
	const password = "aes-strong-password-✓"
	// > 64 KiB payload exercises AES-CTR little-endian counter carry past 0xff.
	largeData := make([]byte, 80<<10)
	for i := range largeData {
		largeData[i] = byte((i*31 + 7) % 251)
	}
	smallData := []byte("short-winzip-aes-entry")

	for _, version := range []uint16{1, 2} {
		for _, strength := range []byte{1, 2, 3} {
			for _, method := range []uint16{zip.Store, zip.Deflate} {
				name := fmt.Sprintf("AE-%d/AES-%d/method-%d", version, 64+int(strength)*64, method)
				t.Run(name, func(t *testing.T) {
					plain := smallData
					if strength == 3 && version == 2 {
						plain = largeData
					}
					rawPayload := plain
					if method == zip.Deflate {
						rawPayload = deflateBytes(t, plain)
					}
					enc := encryptWinZipAES(t, password, strength, rawPayload)

					var crc uint32
					if version == 1 {
						crc = crc32.ChecksumIEEE(plain)
					}

					var buf bytes.Buffer
					zw := zip.NewWriter(&buf)
					w, err := zw.CreateRaw(&zip.FileHeader{
						Name:               "entry.bin",
						Method:             zipMethodWinZipAES,
						Flags:              zipFlagEncrypted,
						CRC32:              crc,
						CompressedSize64:   uint64(len(enc)),
						UncompressedSize64: uint64(len(plain)),
						Extra:              makeWinZipAESExtra(version, strength, method),
					})
					require.NoError(t, err)
					_, err = w.Write(enc)
					require.NoError(t, err)
					require.NoError(t, zw.Close())

					for _, minReads := range []bool{false, true} {
						a, err := DefaultArchiveFactory{}.OpenReader(t.Context(), bytesReaderAtCloser{bytes.NewReader(buf.Bytes())}, int64(buf.Len()), password, minReads)
						require.NoError(t, err)

						e, err := a.Entry("entry.bin")
						require.NoError(t, err)
						assert.False(t, e.CompressedAs(CompressionMethodStore))
						assert.False(t, e.CompressedAs(CompressionMethodDeflate))
						if version == 2 {
							assert.Nil(t, e.CRC32Checksum())
						} else {
							require.NotNil(t, e.CRC32Checksum())
							assert.Equal(t, crc, *e.CRC32Checksum())
						}

						got, err := e.Read(0, 0)
						require.NoError(t, err)
						assert.Equal(t, plain, got)

						rStart, rEnd := int64(5), int64(18)
						gotRange, err := e.Read(rStart, rEnd)
						require.NoError(t, err)
						assert.Equal(t, plain[rStart:rEnd+1], gotRange)

						var sb bytes.Buffer
						n, err := e.Stream(&sb, 0, 0)
						require.NoError(t, err)
						assert.EqualValues(t, len(plain), n)
						assert.Equal(t, plain, sb.Bytes())

						sb.Reset()
						n, err = e.Stream(&sb, rStart, rEnd)
						require.NoError(t, err)
						assert.EqualValues(t, rEnd-rStart+1, n)
						assert.Equal(t, plain[rStart:rEnd+1], sb.Bytes())
						a.Close()
					}

					// Wrong password fails immediately with ErrBadPassword
					aWrong, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), buf.Bytes(), "not-the-password")
					require.NoError(t, err)
					ew, err := aWrong.Entry("entry.bin")
					require.NoError(t, err)
					_, err = ew.Read(0, 0)
					assert.ErrorIs(t, err, ErrBadPassword)
					aWrong.Close()
				})
			}
		}
	}
}

func TestZIPWinZipAESTamperedAuthAndUnsupportedSchemes(t *testing.T) {
	const password = "auth-check-password"
	plain := bytes.Repeat([]byte("authenticated-deflate-data!"), 50)
	deflated := deflateBytes(t, plain)

	t.Run("tampered AE-2 HMAC-SHA1-80 fails even on deflated entry", func(t *testing.T) {
		enc := encryptWinZipAES(t, password, 3, deflated)
		// Flip last byte (inside 10-byte HMAC-SHA1-80 auth code).
		enc[len(enc)-1] ^= 0xff

		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name:               "tampered.bin",
			Method:             zipMethodWinZipAES,
			Flags:              zipFlagEncrypted,
			CRC32:              0,
			CompressedSize64:   uint64(len(enc)),
			UncompressedSize64: uint64(len(plain)),
			Extra:              makeWinZipAESExtra(2, 3, zip.Deflate),
		})
		require.NoError(t, err)
		_, err = w.Write(enc)
		require.NoError(t, err)
		require.NoError(t, zw.Close())

		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), buf.Bytes(), password)
		require.NoError(t, err)
		defer a.Close()
		e, err := a.Entry("tampered.bin")
		require.NoError(t, err)
		_, err = e.Read(0, 0)
		assert.ErrorIs(t, err, zip.ErrChecksum)
		_, err = e.Stream(io.Discard, 0, 0)
		assert.ErrorIs(t, err, zip.ErrChecksum)
	})

	t.Run("AE-1 bad CRC fails even with valid HMAC", func(t *testing.T) {
		enc := encryptWinZipAES(t, password, 3, plain)
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateRaw(&zip.FileHeader{
			Name:               "badcrc.bin",
			Method:             zipMethodWinZipAES,
			Flags:              zipFlagEncrypted,
			CRC32:              crc32.ChecksumIEEE(plain) + 1,
			CompressedSize64:   uint64(len(enc)),
			UncompressedSize64: uint64(len(plain)),
			Extra:              makeWinZipAESExtra(1, 3, zip.Store),
		})
		require.NoError(t, err)
		_, err = w.Write(enc)
		require.NoError(t, err)
		require.NoError(t, zw.Close())

		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), buf.Bytes(), password)
		require.NoError(t, err)
		defer a.Close()
		e, err := a.Entry("badcrc.bin")
		require.NoError(t, err)
		_, err = e.Read(0, 0)
		assert.ErrorIs(t, err, zip.ErrChecksum)
	})

	t.Run("PKWARE strong encryption and WinZip AE-3 rejected with ErrAlgorithm", func(t *testing.T) {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)

		w, err := zw.CreateRaw(&zip.FileHeader{
			Name:               "strong.bin",
			Method:             zip.Store,
			Flags:              zipFlagEncrypted | zipFlagStrongEncrypted,
			CompressedSize64:   32,
			UncompressedSize64: 16,
		})
		require.NoError(t, err)
		_, err = w.Write(make([]byte, 32))
		require.NoError(t, err)

		w, err = zw.CreateRaw(&zip.FileHeader{
			Name:               "ae3.bin",
			Method:             zipMethodWinZipAES,
			Flags:              zipFlagEncrypted,
			CompressedSize64:   64,
			UncompressedSize64: 16,
			Extra:              makeWinZipAESExtra(3, 3, zip.Store),
		})
		require.NoError(t, err)
		_, err = w.Write(make([]byte, 64))
		require.NoError(t, err)
		require.NoError(t, zw.Close())

		a, err := DefaultArchiveFactory{}.OpenBytes(t.Context(), buf.Bytes(), password)
		require.NoError(t, err)
		defer a.Close()

		for _, name := range []string{"strong.bin", "ae3.bin"} {
			e, err := a.Entry(name)
			require.NoError(t, err)
			_, err = e.Read(0, 0)
			assert.ErrorIs(t, err, zip.ErrAlgorithm, name)
		}
	})
}

func TestRemoteEncryptedZIPAndConcurrency(t *testing.T) {
	const password = "remote-zip-password"
	zcPlain := bytes.Repeat([]byte("remote-zipcrypto-stored!"), 300)
	aesPlain := bytes.Repeat([]byte("remote-aes256-deflated!"), 400)
	aesDef := deflateBytes(t, aesPlain)

	zcEnc := encryptZipCrypto(password, zcPlain, byte(crc32.ChecksumIEEE(zcPlain)>>24))
	aesEnc := encryptWinZipAES(t, password, 3, aesDef)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "zc_stored.txt",
		Method:             zip.Store,
		Flags:              zipFlagEncrypted,
		CRC32:              crc32.ChecksumIEEE(zcPlain),
		CompressedSize64:   uint64(len(zcEnc)),
		UncompressedSize64: uint64(len(zcPlain)),
	})
	require.NoError(t, err)
	_, err = w.Write(zcEnc)
	require.NoError(t, err)

	w, err = zw.CreateRaw(&zip.FileHeader{
		Name:               "aes_deflate.txt",
		Method:             zipMethodWinZipAES,
		Flags:              zipFlagEncrypted,
		CRC32:              0,
		CompressedSize64:   uint64(len(aesEnc)),
		UncompressedSize64: uint64(len(aesPlain)),
		Extra:              makeWinZipAESExtra(2, 3, zip.Deflate),
	})
	require.NoError(t, err)
	_, err = w.Write(aesEnc)
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	zipBytes := buf.Bytes()

	for _, cacheAll := range []int64{1, 1 << 20} {
		client := newMemoryRangeClient(zipBytes, -1, nil)
		httpFactory := NewHTTPArchiveFactory(client, RemoteArchiveConfig{
			Timeout:             time.Second,
			CacheAllThreshold:   cacheAll,
			CacheSizeThreshold:  1 << 20,
			CacheCountThreshold: 32,
		})
		u, err := url.AbsoluteURLFromString("http://example.test/secret.cbz")
		require.NoError(t, err)

		a, err := httpFactory.Open(t.Context(), u, password)
		require.NoError(t, err)

		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ez, err := a.Entry("zc_stored.txt")
				assert.NoError(t, err)
				dz, err := ez.Read(0, 0)
				assert.NoError(t, err)
				assert.Equal(t, zcPlain, dz)

				ea, err := a.Entry("aes_deflate.txt")
				assert.NoError(t, err)
				da, err := ea.Read(0, 0)
				assert.NoError(t, err)
				assert.Equal(t, aesPlain, da)
			}()
		}
		wg.Wait()
		a.Close()
	}
}
