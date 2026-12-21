package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/internal/byterange"
	"github.com/readium/zran"
	"golang.org/x/text/encoding/charmap"
)

// ZIPOptions are options of the ZIP archives read with Go's archive/zip.
type ZIPOptions struct {
	// Decompressors are registered on the reader of each archive, by
	// compression method, rather than for the whole process with
	// zip.RegisterDecompressor, which panics when a method is registered
	// twice.
	Decompressors map[uint16]zip.Decompressor

	// DecodeName decodes the name of an entry which the archive doesn't mark
	// as UTF-8 (zip.File.NonUTF8), e.g. from the code page of the system the
	// archive was made on. A name which isn't valid UTF-8, once decoded or
	// when DecodeName is nil, is decoded from code page 437, the original
	// encoding of ZIP names. DecodeName isn't called when DecodeNames is set.
	DecodeName func(name string) string

	// DecodeNames decodes all together the names of the entries which the
	// archive doesn't mark as UTF-8, in central-directory order. A name which
	// isn't valid UTF-8 once decoded, or when the slice returned isn't as long
	// as the one given, falls back to code page 437.
	DecodeNames func(names []string) []string
}

// GoZIPArchiveConfig describes a ZIP archive read by a zip.Reader made by
// the caller: see [NewGoZIPArchiveWithConfig].
type GoZIPArchiveConfig struct {
	ZIPOptions

	// Size is the size of the archive, as given to zip.NewReader, or 0 when
	// unknown. It bounds the sizes the entries declare.
	Size int64

	// Path is the local file the archive is read from, if any, and FileInfo
	// identifies the file opened at Path, from the Stat of its handle.
	Path     string
	FileInfo fs.FileInfo

	// MinimizeReads reads compressed entries whole in one read of their raw
	// bytes, for an archive whose reads are costly, such as a remote one.
	MinimizeReads bool

	// Password decrypts password-protected ZIP entries (ZipCrypto and WinZip
	// AES-128/192/256 AE-1/AE-2).
	Password string
}

type gozipArchiveEntry struct {
	file          *zip.File
	name          string
	minimizeReads bool
	password      string
	decompressors map[uint16]zip.Decompressor

	// archiveSize is the size of the archive, or 0 when unknown. It bounds
	// the sizes declared by the entry: see checkSizes.
	archiveSize int64

	// path is the filesystem path of the archive when it was opened from a
	// local file, or empty otherwise. It unlocks streaming an entry's raw
	// bytes straight from a file handle (kernel sendfile fast path).
	path string
	// fileInfo identifies the file opened at path: the path may name another
	// file since, e.g. after the archive was replaced.
	fileInfo fs.FileInfo

	gi zran.Index
	gm sync.Mutex
}

// zipFlagEncrypted is the general-purpose bit flag marking an encrypted entry,
// whose raw bytes are not the actual content.
const zipFlagEncrypted = 0x1

// zipFlagDataDescriptor is the general-purpose bit flag marking an entry whose
// sizes and checksum follow its data.
const zipFlagDataDescriptor = 0x8

// maxDeflateRatio is the maximum compression ratio of deflate: a 258-byte
// match takes at least two bits to encode.
const maxDeflateRatio = 1032

// checkSizes returns an error when the sizes the archive declares for the
// entry can't be true: data larger than the archive itself, stored content
// whose length differs from the data's, or deflated content larger than
// deflate can expand to. They are untrusted, and buffers are allocated from
// them: a few hundred bytes of crafted archive could otherwise require
// gigabytes of memory.
func (e *gozipArchiveEntry) holdsNothing() bool {
	return e.file.CompressedSize64 == 0 && e.file.UncompressedSize64 == 0
}

func (e *gozipArchiveEntry) contentSize() int64 {
	return int64(min(e.file.UncompressedSize64, math.MaxInt64))
}

func (e *gozipArchiveEntry) isEncrypted() bool {
	return e.file.Flags&zipFlagEncrypted != 0
}

func (e *gozipArchiveEntry) readRaw() bool {
	if e.holdsNothing() {
		return true
	}
	return e.file.Method == zip.Store && !e.isEncrypted()
}

func checkUnencryptedSizes(f *zip.File, method uint16, payloadSize uint64) error {
	switch method {
	case zip.Store:
		if f.UncompressedSize64 != payloadSize {
			return errors.Wrapf(zip.ErrFormat, "%s: stored entry of %d bytes declared as %d bytes", f.Name, payloadSize, f.UncompressedSize64)
		}
	case zip.Deflate:
		if payloadSize < math.MaxUint64/maxDeflateRatio-1 && f.UncompressedSize64 > (payloadSize+1)*maxDeflateRatio {
			return errors.Wrapf(zip.ErrFormat, "%s: %d deflated bytes declared as %d bytes", f.Name, payloadSize, f.UncompressedSize64)
		}
	}
	return nil
}

func (e *gozipArchiveEntry) checkSizes() error {
	f := e.file
	if strings.HasSuffix(f.Name, "/") && f.UncompressedSize64 != 0 {
		// Go's reader refuses it too, but only once room is made for it.
		return errors.Wrapf(zip.ErrFormat, "%s: directory declared with %d bytes", f.Name, f.UncompressedSize64)
	}
	if e.archiveSize > 0 && f.CompressedSize64 > uint64(e.archiveSize) {
		return errors.Wrapf(zip.ErrFormat, "%s: compressed size %d larger than the archive", f.Name, f.CompressedSize64)
	}
	if e.isEncrypted() && !e.holdsNothing() {
		if f.Flags&zipFlagStrongEncrypted != 0 {
			return errors.Wrapf(zip.ErrAlgorithm, "%s: PKWARE strong encryption not supported", f.Name)
		}
		if e.password == "" {
			// Go's reader ignores the flag, and would hand out the bytes as they
			// are stored.
			return errors.Wrapf(zip.ErrAlgorithm, "%s: encrypted entry", f.Name)
		}
		if f.Method == zipMethodWinZipAES {
			info, err := parseWinZipAESExtra(f.Extra)
			if err != nil {
				return err
			}
			overhead := info.overhead()
			if f.CompressedSize64 < overhead {
				return errors.Wrapf(zip.ErrFormat, "%s: truncated WinZip AES entry", f.Name)
			}
			return checkUnencryptedSizes(f, info.actualMethod, f.CompressedSize64-overhead)
		}
		if f.CompressedSize64 < zipCryptoHeaderLen {
			return errors.Wrapf(zip.ErrFormat, "%s: truncated ZipCrypto entry", f.Name)
		}
		return checkUnencryptedSizes(f, f.Method, f.CompressedSize64-zipCryptoHeaderLen)
	}
	return checkUnencryptedSizes(f, f.Method, f.CompressedSize64)
}

type shiftedReaderAt struct {
	offset int64
	data   []byte
}

func (s shiftedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < s.offset {
		return 0, errors.New("read before shifted section")
	}
	rel := off - s.offset
	if rel >= int64(len(s.data)) {
		return 0, io.EOF
	}
	n := copy(p, s.data[rel:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

type checksumReader struct {
	r        io.Reader
	file     *zip.File
	hash     hash.Hash32
	checkCRC bool
	read     uint64
	err      error
}

func (r *checksumReader) Read(b []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.r.Read(b)
	if n > 0 {
		r.read += uint64(n)
		if r.checkCRC {
			_, _ = r.hash.Write(b[:n])
		}
	}
	if err == io.EOF {
		if r.read != r.file.UncompressedSize64 {
			err = io.ErrUnexpectedEOF
		} else if r.checkCRC && (r.file.CRC32 != 0 || r.file.Flags&zipFlagDataDescriptor != 0) && r.hash.Sum32() != r.file.CRC32 {
			err = zip.ErrChecksum
		}
	}
	r.err = err
	return n, err
}

func (e *gozipArchiveEntry) verified(r io.Reader, raw bool) io.Reader {
	if !raw {
		return r
	}
	return &checksumReader{r: r, file: e.file, hash: crc32.NewIEEE(), checkCRC: true}
}

func (e *gozipArchiveEntry) verifiedEncrypted(r io.Reader, checkCRC bool) io.Reader {
	var h hash.Hash32
	if checkCRC {
		h = crc32.NewIEEE()
	}
	return &checksumReader{r: r, file: e.file, hash: h, checkCRC: checkCRC}
}

// hasRawFileAccess reports whether the entry's raw bytes can be served
// directly from the archive's file on disk.
func (e *gozipArchiveEntry) hasRawFileAccess() bool {
	return e.path != "" && e.file.Flags&zipFlagEncrypted == 0
}

// streamRawFromFile copies length raw bytes of the entry, skipping the first
// start bytes, straight from a fresh handle on the archive file. The source
// reaching w is a bare *os.File (wrapped only by io.CopyN's *io.LimitedReader,
// which the runtime unwraps), so the kernel sendfile fast path is preserved
// when w is a network connection. handled is false when the fast path could
// not be attempted and the caller should fall back before writing anything,
// e.g. when the path of the archive names another file since it was opened:
// the offsets of the entry are only valid in the archive opened.
func (e *gozipArchiveEntry) streamRawFromFile(w io.Writer, start int64, length int64) (n int64, err error, handled bool) {
	offset, err := e.file.DataOffset()
	if err != nil {
		return 0, nil, false
	}
	return streamRawFromLocalFile(e.path, e.fileInfo, offset, start, length, w)
}

// Stable implements StableEntry: the entries of a local archive are read
// from the file opened, even once its path names another file.
func (e *gozipArchiveEntry) Stable() bool {
	return e.path != "" && e.fileInfo != nil
}

func (e *gozipArchiveEntry) Path() string {
	if e.name != "" {
		return e.name
	}
	return path.Clean(e.file.Name)
}

func (e *gozipArchiveEntry) Length() uint64 {
	return e.file.UncompressedSize64
}

func (e *gozipArchiveEntry) CompressedLength() uint64 {
	if !e.isEncrypted() && e.file.Method == zip.Store {
		return 0
	}
	return e.file.CompressedSize64
}

func (e *gozipArchiveEntry) CRC32Checksum() *uint32 {
	if e.isEncrypted() && e.file.Method == zipMethodWinZipAES {
		if info, err := parseWinZipAESExtra(e.file.Extra); err == nil && info.version == 2 {
			// WinZip AE-2 intentionally omits CRC32 (set to 0) and uses HMAC-SHA1-80.
			return nil
		}
	}
	c := e.file.CRC32
	return &c
}

func (e *gozipArchiveEntry) CompressedAs(compressionMethod CompressionMethod) bool {
	if e.isEncrypted() && !e.holdsNothing() {
		return false
	}
	switch compressionMethod {
	case CompressionMethodDeflate:
		return e.file.Method == zip.Deflate
	case CompressionMethodStore:
		return e.file.Method == zip.Store
	default:
		return false
	}
}

// This is a special mode to minimize the number of reads from the underlying reader.
// It's especially useful when trying to stream the ZIP from a remote file, e.g.
// cloud storage. It's only enabled when trying to read the entire file and the entry
// is DEFLATE-compressed (callers feed the raw stream directly to flate/zran).
// Care needs to be taken to cover every edge case.
func (e *gozipArchiveEntry) couldMinimizeReads() bool {
	return e.minimizeReads && e.file.Method == zip.Deflate && !e.isEncrypted() && !e.holdsNothing()
}

func (e *gozipArchiveEntry) Read(start int64, end int64) ([]byte, error) {
	start, valid := byterange.Normalize(start, end)
	if !valid {
		return nil, errors.New("range not satisfiable")
	}
	if err := e.checkSizes(); err != nil {
		return nil, err
	}
	if e.holdsNothing() {
		return []byte{}, nil
	}
	whole := start == 0 && end == 0
	if !whole {
		// Ranges are allocated, so they are clamped to the entry first:
		// callers may ask for more than there is.
		size := e.contentSize()
		if start >= size {
			return []byte{}, nil
		}
		end = min(end, size-1)
		whole = start == 0 && end == size-1
	}

	encrypted := e.isEncrypted()
	minimizeReads := e.couldMinimizeReads()
	raw := e.readRaw()

	var f io.Reader
	var err error
	var encCheckCRC bool
	if encrypted {
		rc, checkCRC, oerr := e.openEncrypted()
		if oerr != nil {
			return nil, oerr
		}
		defer func() { _ = rc.Close() }()
		f = rc
		encCheckCRC = checkCRC
	} else if minimizeReads {
		f, err = e.file.OpenRaw()
		if err != nil {
			return nil, err
		}
	} else if raw {
		// Raw bytes == content for stored entries; OpenRaw skips the CRC32
		// pass and returns a seekable reader, so a ranged read seeks to the
		// range start instead of reading and discarding the prefix — which
		// for a remote archive would download the whole prefix.
		f, err = e.file.OpenRaw()
		if err != nil {
			return nil, err
		}
	} else {
		rc, err := e.file.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		f = rc
	}

	if minimizeReads {
		// If uncompressed size is smaller than 1MB, it's not worth
		// using deflate random access, because the state itself takes memory.
		// We also skip using zrand logic if the entire file is being requested,
		// because that means the client probably won't need a partial range.
		if whole || e.file.UncompressedSize64 < ZRandCutoff {
			compressedData, err := readWhole(f, e.file.CompressedSize64)
			if err != nil {
				return nil, err
			}
			frdr := flate.NewReader(bytes.NewReader(compressedData))
			defer frdr.Close()
			f = frdr
		} else {
			e.gm.Lock()
			var lastCompressedOffset int64
			for _, v := range e.gi {
				if v.CompressedOffset > lastCompressedOffset && v.UncompressedOffset <= start {
					lastCompressedOffset = v.CompressedOffset
				}
			}
			e.gm.Unlock()

			if uint64(lastCompressedOffset) > e.file.CompressedSize64 {
				return nil, io.ErrUnexpectedEOF
			}
			if _, err := f.(io.Seeker).Seek(lastCompressedOffset, io.SeekStart); err != nil {
				return nil, err
			}
			compressedTail, err := readWhole(f, e.file.CompressedSize64-uint64(lastCompressedOffset))
			if err != nil {
				return nil, err
			}

			// This special reader lets us restore the decompressor state at known offsets
			// which is useful when a client has already requested previous parts of the file,
			// such as when a web browser requests subsequent byte ranges for media playback.
			sec := io.NewSectionReader(shiftedReaderAt{offset: lastCompressedOffset, data: compressedTail}, 0, int64(min(e.file.CompressedSize64, math.MaxInt64)))
			fzr, err := zran.NewDReader(sec) // Default interval = 1MB, same as current ZRandCutoff
			if err != nil {
				return nil, err
			}
			e.gm.Lock()
			defer e.gm.Unlock()
			defer func() {
				e.gi = fzr.Index
			}()
			defer fzr.Close()
			if len(e.gi) > 0 {
				fzr.Index = e.gi
			}

			f = fzr
		}
	}

	if whole {
		if encrypted {
			f = e.verifiedEncrypted(f, encCheckCRC)
		} else {
			f = e.verified(f, minimizeReads || raw)
		}
		data, err := readWhole(f, e.file.UncompressedSize64)
		if err == nil {
			err = checkEnd(f)
		}
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		return data, nil
	}
	if start > 0 {
		if skr, ok := f.(io.Seeker); ok {
			_, err = skr.Seek(start, io.SeekStart)
		} else {
			_, err = io.CopyN(io.Discard, f, start)
		}
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	return readWhole(f, uint64(end-start+1))
}

func (e *gozipArchiveEntry) Stream(w io.Writer, start int64, end int64) (int64, error) {
	start, valid := byterange.Normalize(start, end)
	if !valid {
		return -1, errors.New("range not satisfiable")
	}
	if err := e.checkSizes(); err != nil {
		return -1, err
	}
	if e.holdsNothing() {
		return 0, nil
	}

	size := e.contentSize()
	whole := start == 0 && end == 0
	if !whole {
		if start >= size {
			return 0, nil
		}
		end = min(end, size-1)
		if start == 0 && end == size-1 {
			whole = true
			start, end = 0, 0
		}
	}

	// For ranged reads of stored entries on disk, the raw bytes are the content,
	// so they can be streamed directly from the archive file on disk, preserving
	// kernel sendfile fast paths.
	if !whole && e.file.Method == zip.Store && e.hasRawFileAccess() {
		length := min(byterange.Length(start, end), size-start)
		if n, err, handled := e.streamRawFromFile(w, start, length); handled {
			return n, err
		}
	}

	encrypted := e.isEncrypted()
	minimizeReads := e.couldMinimizeReads() && whole
	raw := e.readRaw()

	var f io.Reader
	var err error
	var encCheckCRC bool
	if encrypted {
		rc, checkCRC, oerr := e.openEncrypted()
		if oerr != nil {
			return -1, oerr
		}
		defer func() { _ = rc.Close() }()
		f = rc
		encCheckCRC = checkCRC
	} else if minimizeReads {
		f, err = e.file.OpenRaw()
		if err != nil {
			return -1, err
		}
	} else if raw {
		// Raw bytes == content for stored entries; OpenRaw returns a seekable
		// reader on the archive's own handle.
		f, err = e.file.OpenRaw()
		if err != nil {
			return -1, err
		}
	} else {
		rc, err := e.file.Open()
		if err != nil {
			return -1, err
		}
		defer rc.Close()
		f = rc
	}

	if minimizeReads {
		// Small entries are read in one go. Larger ones are read in chunks
		// as large, rather than all at once: the writer may stop the stream
		// early, e.g. when enforcing a size limit.
		var compressed io.Reader
		if e.file.CompressedSize64 <= streamCopyBufferSize {
			compressedData, err := readWhole(f, e.file.CompressedSize64)
			if err != nil {
				return -1, err
			}
			compressed = bytes.NewReader(compressedData)
		} else {
			compressed = bufio.NewReaderSize(f, streamCopyBufferSize)
		}
		frdr := flate.NewReader(compressed)
		defer frdr.Close()
		f = frdr
	}

	bufferSize := smallCopyBufferSize
	if !encrypted && e.file.Method == zip.Store && e.minimizeReads {
		bufferSize = streamCopyBufferSize
	}

	if whole {
		if encrypted {
			f = e.verifiedEncrypted(f, encCheckCRC)
		} else {
			f = e.verified(f, minimizeReads || raw)
		}
		n, err := copyRange(w, f, size, bufferSize)
		switch err {
		case io.EOF:
			// Shorter than the entry it declares, e.g. truncated.
			err = io.ErrUnexpectedEOF
		case nil:
			err = checkEnd(f)
		}
		return n, err
	}
	if start > 0 {
		if skr, ok := f.(io.Seeker); ok {
			if _, err := skr.Seek(start, io.SeekStart); err != nil {
				return -1, err
			}
		} else if _, err := io.CopyN(io.Discard, f, start); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return -1, err
		}
	}
	n, err := copyRange(w, f, end-start+1, bufferSize)
	if err == io.EOF {
		// Shorter than the entry it declares, e.g. truncated.
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// checkEnd returns an error unless r, an entry read up to its declared length,
// ends there: a longer entry is invalid, and the checksum of an entry is only
// verified at its end, which the reads up to its length may not reach.
func checkEnd(r io.Reader) error {
	return checkEndWithErr(r, zip.ErrFormat)
}

func (e *gozipArchiveEntry) StreamCompressed(w io.Writer) (int64, error) {
	if e.isEncrypted() {
		return -1, errors.Wrapf(zip.ErrAlgorithm, "%s: encrypted entry", e.file.Name)
	}
	if e.file.Method == zip.Store {
		return -1, errors.New("not a compressed resource")
	}
	if err := e.checkSizes(); err != nil {
		return -1, err
	}
	if e.hasRawFileAccess() {
		if n, err, handled := e.streamRawFromFile(w, 0, int64(e.file.CompressedSize64)); handled {
			return n, err
		}
	}
	f, err := e.file.OpenRaw()
	if err != nil {
		return -1, err
	}

	return io.Copy(w, f)
}

func (e *gozipArchiveEntry) StreamCompressedGzip(w io.Writer) (int64, error) {
	if e.isEncrypted() || e.file.Method != zip.Deflate {
		return -1, errors.New("not a deflate-compressed resource")
	}
	if e.file.UncompressedSize64 > math.MaxUint32 {
		return -1, errors.New("uncompressed size > 2^32 too large for GZIP")
	}
	if err := e.checkSizes(); err != nil {
		return -1, err
	}
	var f io.Reader
	if !e.hasRawFileAccess() {
		var err error
		f, err = e.file.OpenRaw()
		if err != nil {
			return -1, err
		}
	}

	// Header
	buf := [10]byte{0: gzipID1, 1: gzipID2, 2: gzipDeflate, 9: 255}
	// No extra, no name, no comment, no mod time, no compress level hint, unknown OS

	n, err := w.Write(buf[:10])
	if err != nil {
		return -1, errors.Wrap(err, "failed to write GZIP header")
	}

	var nn int64
	if f == nil {
		// The deflate body is copied straight from the archive file so the
		// kernel sendfile fast path applies between header and trailer.
		var handled bool
		nn, err, handled = e.streamRawFromFile(w, 0, int64(e.file.CompressedSize64))
		if !handled {
			var oerr error
			f, oerr = e.file.OpenRaw()
			if oerr != nil {
				return int64(n), oerr
			}
			nn, err = io.Copy(w, f)
		}
	} else {
		nn, err = io.Copy(w, f)
	}
	if err != nil {
		return int64(n), errors.Wrap(err, "failed copying deflated bytes")
	}

	// Trailer
	binary.LittleEndian.PutUint32(buf[:4], e.file.CRC32)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(e.file.UncompressedSize64))
	nnn, err := w.Write(buf[:8])
	if err != nil {
		return int64(n) + nn, errors.Wrap(err, "failed writing GZIP trailer")
	}
	return int64(n) + nn + int64(nnn), nil
}

func (e *gozipArchiveEntry) ReadCompressed() ([]byte, error) {
	if e.isEncrypted() {
		return nil, errors.Wrapf(zip.ErrAlgorithm, "%s: encrypted entry", e.file.Name)
	}
	if e.file.Method == zip.Store {
		return nil, errors.New("not a compressed resource")
	}
	if err := e.checkSizes(); err != nil {
		return nil, err
	}
	f, err := e.file.OpenRaw()
	if err != nil {
		return nil, err
	}
	return readWhole(f, e.file.CompressedSize64)
}

func (e *gozipArchiveEntry) ReadCompressedGzip() ([]byte, error) {
	if e.isEncrypted() || e.file.Method != zip.Deflate {
		return nil, errors.New("not a deflate-compressed resource")
	}
	if e.file.UncompressedSize64 > math.MaxUint32 {
		return nil, errors.New("uncompressed size > 2^32 too large for GZIP")
	}
	if err := e.checkSizes(); err != nil {
		return nil, err
	}
	f, err := e.file.OpenRaw()
	if err != nil {
		return nil, err
	}

	raw, err := readWhole(f, e.file.CompressedSize64)
	if err != nil {
		return nil, err
	}

	compressedData := make([]byte, len(raw)+GzipWrapperLength)
	copy(compressedData[10:], raw)

	// Header
	compressedData[0] = gzipID1
	compressedData[1] = gzipID2
	compressedData[2] = gzipDeflate
	compressedData[9] = 255
	// No extra, no name, no comment, no mod time, no compress level hint, unknown OS

	// Trailer
	binary.LittleEndian.PutUint32(compressedData[10+len(raw):], e.file.CRC32)
	binary.LittleEndian.PutUint32(compressedData[10+len(raw)+4:], uint32(e.file.UncompressedSize64))

	return compressedData, nil
}

// An archive from a zip file using go's stdlib
type gozipArchive struct {
	zip           *zip.Reader
	closer        func() error
	minimizeReads bool
	password      string
	decompressors map[uint16]zip.Decompressor

	// size is the size of the archive, or 0 when unknown.
	size int64

	// path is the filesystem path of the archive when it was opened from a
	// local file, or empty otherwise. See gozipArchiveEntry.path.
	path string
	// fileInfo identifies the file opened at path.
	fileInfo fs.FileInfo

	decodeName  func(string) string
	decodeNames func([]string) []string

	// nameIndex maps each entry's cleaned path to its *zip.File, giving O(1)
	// lookups instead of a linear scan. Built once, lazily.
	indexOnce sync.Once
	paths     []string
	nameIndex map[string]*zip.File
	spellings map[string]string

	// cachedEntries holds lazily-created *gozipArchiveEntry wrappers, keyed by
	// canonical entry path. Wrappers are shared so per-entry read state (e.g.
	// the deflate random-access index) persists across reads of the same entry.
	cachedEntries sync.Map
}

func isDirectory(f *zip.File) bool {
	return strings.HasSuffix(f.Name, "/") || (f.FileInfo().IsDir() && f.UncompressedSize64 == 0)
}

func entryPath(f *zip.File, name string) (p string, rewritten bool) {
	if isDirectory(f) {
		return "", false
	}
	if !utf8.ValidString(name) {
		// Code page 437, the original encoding of ZIP names, decodes any byte.
		name, _ = charmap.CodePage437.NewDecoder().String(name)
	}
	p, cleaned := pathOf(name)
	if !fs.ValidPath(p) {
		return "", false
	}
	return p, name != f.Name || p != cleaned
}

func (a *gozipArchive) decodedNames() []string {
	files := a.zip.File
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}
	if a.decodeNames != nil {
		var nonUTF8 []string
		var idxs []int
		for i, f := range files {
			if f.NonUTF8 {
				nonUTF8 = append(nonUTF8, f.Name)
				idxs = append(idxs, i)
			}
		}
		if len(nonUTF8) > 0 {
			decoded := a.decodeNames(nonUTF8)
			if len(decoded) == len(nonUTF8) {
				for j, idx := range idxs {
					names[idx] = decoded[j]
				}
			}
		}
		return names
	}
	if a.decodeName != nil {
		for i, f := range files {
			if f.NonUTF8 {
				names[i] = a.decodeName(f.Name)
			}
		}
	}
	return names
}

// buildIndex populates paths, nameIndex, and spellings from the archive's
// central directory.
func (a *gozipArchive) buildIndex() {
	files := a.zip.File
	decoded := a.decodedNames()

	resolved := make([]string, len(files))
	rewritten := make([]bool, len(files))
	var genuine map[string]struct{}

	for i, f := range files {
		p, rw := entryPath(f, decoded[i])
		resolved[i], rewritten[i] = p, rw
		if p != "" && !rw {
			if genuine == nil {
				genuine = make(map[string]struct{}, len(files))
			}
			genuine[p] = struct{}{}
		}
	}

	nameIndex := make(map[string]*zip.File, len(files))
	paths := make([]string, 0, len(files))
	var spellings map[string]string

	for i, f := range files {
		p := resolved[i]
		if p == "" {
			continue
		}
		if rewritten[i] {
			if _, ok := genuine[p]; ok {
				continue
			}
		}
		if _, ok := nameIndex[p]; ok {
			continue
		}
		nameIndex[p] = f
		paths = append(paths, p)
		if rewritten[i] {
			if rawP, _ := pathOf(f.Name); rawP != "" && rawP != p {
				if spellings == nil {
					spellings = make(map[string]string)
				}
				if _, exists := spellings[rawP]; !exists {
					spellings[rawP] = p
				}
			}
		}
	}
	for k := range spellings {
		if _, ok := nameIndex[k]; ok {
			delete(spellings, k)
		}
	}

	a.paths = paths
	a.nameIndex = nameIndex
	a.spellings = spellings
}

// wrap returns the shared entry wrapper for f, creating it on first access.
// LoadOrStore guarantees a single wrapper per entry even under concurrent Get.
func (a *gozipArchive) wrap(cleanPath string, f *zip.File) *gozipArchiveEntry {
	if e, ok := a.cachedEntries.Load(cleanPath); ok {
		return e.(*gozipArchiveEntry)
	}
	entry := &gozipArchiveEntry{
		file:          f,
		name:          cleanPath,
		minimizeReads: a.minimizeReads,
		password:      a.password,
		decompressors: a.decompressors,
		archiveSize:   a.size,
		path:          a.path,
		fileInfo:      a.fileInfo,
	}
	actual, _ := a.cachedEntries.LoadOrStore(cleanPath, entry)
	return actual.(*gozipArchiveEntry)
}

// Close implements Archive
func (a *gozipArchive) Close() {
	a.closer()
}

// Entries implements Archive
func (a *gozipArchive) Entries() []Entry {
	a.indexOnce.Do(a.buildIndex)
	entries := make([]Entry, len(a.paths))
	for i, p := range a.paths {
		entries[i] = a.wrap(p, a.nameIndex[p])
	}
	return entries
}

// WalkEntries implements [EntriesWalker].
func (a *gozipArchive) WalkEntries(ctx context.Context, fn func(Entry) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.indexOnce.Do(a.buildIndex)
	for _, p := range a.paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fn(a.wrap(p, a.nameIndex[p])); err != nil {
			if err == fs.SkipAll {
				return nil
			}
			return err
		}
	}
	return nil
}

// Entry implements Archive
func (a *gozipArchive) Entry(p string) (Entry, error) {
	if !validLookupPath(p) {
		return nil, fs.ErrNotExist
	}
	cpath := path.Clean(p)

	// Check for an already-wrapped entry first.
	if aentry, ok := a.cachedEntries.Load(cpath); ok {
		return aentry.(Entry), nil
	}

	a.indexOnce.Do(a.buildIndex)
	if f, ok := a.nameIndex[cpath]; ok {
		return a.wrap(cpath, f), nil
	}
	if canon, ok := a.spellings[cpath]; ok {
		return a.wrap(canon, a.nameIndex[canon]), nil
	}
	return nil, fs.ErrNotExist
}

func newGoZIPArchive(zr *zip.Reader, closer func() error, config GoZIPArchiveConfig) *gozipArchive {
	var decompressors map[uint16]zip.Decompressor
	if len(config.Decompressors) > 0 {
		decompressors = maps.Clone(config.Decompressors)
		for method, d := range decompressors {
			zr.RegisterDecompressor(method, d)
		}
	}
	var size int64
	if config.Size > 0 {
		size = config.Size
	}
	return &gozipArchive{
		zip:           zr,
		closer:        closer,
		minimizeReads: config.MinimizeReads,
		password:      config.Password,
		decompressors: decompressors,
		size:          size,
		path:          config.Path,
		fileInfo:      config.FileInfo,
		decodeName:    config.DecodeName,
		decodeNames:   config.DecodeNames,
	}
}

// NewGoZIPArchiveWithConfig returns the archive read by zr, a zip.Reader made
// by the caller, configured with config. The decompressors of config are
// registered on zr.
func NewGoZIPArchiveWithConfig(zr *zip.Reader, closer func() error, config GoZIPArchiveConfig) Archive {
	return newGoZIPArchive(zr, closer, config)
}

func NewGoZIPArchive(zip *zip.Reader, closer func() error, minimizeReads bool) Archive {
	return newGoZIPArchive(zip, closer, GoZIPArchiveConfig{
		MinimizeReads: minimizeReads,
	})
}

type gozipArchiveFactory struct {
	options *ZIPOptions
}

func (e gozipArchiveFactory) config(size int64) GoZIPArchiveConfig {
	var cfg GoZIPArchiveConfig
	if e.options != nil {
		cfg.ZIPOptions = *e.options
	}
	cfg.Size = size
	return cfg
}

// Open implements ArchiveFactory
func (e gozipArchiveFactory) Open(filepath string, password string) (Archive, error) {
	// The size and identity are those of the file opened, which its path may
	// not name anymore later.
	f, err := os.Open(filepath)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return e.openFile(f, fi, filepath, password)
}

func (e gozipArchiveFactory) openFile(f *os.File, fi fs.FileInfo, filepath string, password string) (Archive, error) {
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	cfg := e.config(fi.Size())
	cfg.Path = filepath
	cfg.FileInfo = fi
	cfg.Password = password
	return newGoZIPArchive(zr, f.Close, cfg), nil
}

// OpenBytes implements ArchiveFactory
func (e gozipArchiveFactory) OpenBytes(data []byte, password string) (Archive, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	cfg := e.config(int64(len(data)))
	cfg.Password = password
	return newGoZIPArchive(r, func() error { return nil }, cfg), nil
}

type ReaderAtCloser interface {
	io.Closer
	io.ReaderAt
}

// OpenReader implements ArchiveFactory
func (e gozipArchiveFactory) OpenReader(reader ReaderAtCloser, size int64, password string, minimizeReads bool) (Archive, error) {
	r, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, err
	}
	cfg := e.config(size)
	cfg.MinimizeReads = minimizeReads
	cfg.Password = password
	return newGoZIPArchive(r, reader.Close, cfg), nil
}
