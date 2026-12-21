package archive

import (
	"bytes"
	"context"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwaples/rardecode/v2"
	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/internal/byterange"
	"golang.org/x/text/encoding/charmap"
)

// DefaultRARMaxDictionarySize bounds the RAR decompression dictionary size
// (128 MiB). It covers standard RAR4 (<= 4 MiB) and RAR5 (default 32 MiB,
// up to 128 MiB) archives while preventing OOM bombs (CVE-2025-11579).
const DefaultRARMaxDictionarySize = 128 << 20

// RAROptions are options for RAR archives read with github.com/nwaples/rardecode/v2.
type RAROptions struct {
	// MaxDictionarySize sets the maximum decompression dictionary size in
	// bytes. When <= 0, DefaultRARMaxDictionarySize is used.
	MaxDictionarySize int64

	// DecodeName decodes the name of a legacy RAR4 entry that is not marked as
	// Unicode. A name which isn't valid UTF-8 once decoded or when DecodeName
	// is nil falls back to code page 437. DecodeName isn't called when
	// DecodeNames is set.
	DecodeName func(name string) string

	// DecodeNames decodes all legacy non-Unicode RAR4 entry names together in
	// archive order. A name which isn't valid UTF-8 once decoded, or when the
	// returned slice length differs, falls back to code page 437.
	DecodeNames func(names []string) []string
}

// RARArchiveConfig describes a RAR archive opened from an io.ReaderAt.
type RARArchiveConfig struct {
	RAROptions

	// Password decrypts password-protected RAR archives or entries.
	Password string

	// Path is the local file the archive is read from, if any, and FileInfo
	// identifies the file opened at Path, from the Stat of its handle.
	Path     string
	FileInfo fs.FileInfo

	// MinimizeReads uses larger read buffers suitable for costly underlying
	// readers such as remote HTTP/S3/GCS archives.
	MinimizeReads bool
}

const virtualRARName = "archive.rar"

// singleFileFS exposes a single io.ReaderAt as an fs.FS containing only
// virtualRARName. Passing it to rardecode.FileSystem keeps every open bound to
// the originally opened handle (preserving inode stability across file
// replacement and supporting in-memory / remote readers) and prevents
// rardecode from probing the host filesystem for multi-volume continuations.
type singleFileFS struct {
	ra   io.ReaderAt
	size int64
}

func (s singleFileFS) Open(name string) (fs.File, error) {
	if name != virtualRARName {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &sectionFSFile{
		SectionReader: io.NewSectionReader(s.ra, 0, s.size),
		name:          virtualRARName,
		size:          s.size,
	}, nil
}

type sectionFSFile struct {
	*io.SectionReader
	name string
	size int64
}

func (f *sectionFSFile) Stat() (fs.FileInfo, error) {
	return sectionFileInfo{name: f.name, size: f.size}, nil
}

func (f *sectionFSFile) Close() error { return nil }

type sectionFileInfo struct {
	name string
	size int64
}

func (fi sectionFileInfo) Name() string       { return fi.name }
func (fi sectionFileInfo) Size() int64        { return fi.size }
func (fi sectionFileInfo) Mode() fs.FileMode  { return 0o444 }
func (fi sectionFileInfo) ModTime() time.Time { return time.Time{} }
func (fi sectionFileInfo) IsDir() bool        { return false }
func (fi sectionFileInfo) Sys() any           { return nil }

type rarChecksumReader struct {
	r        io.Reader
	expected uint64
	crc      *uint32
	hash     hash.Hash32
	read     uint64
	err      error
}

func (r *rarChecksumReader) Read(b []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.r.Read(b)
	if n > 0 {
		r.read += uint64(n)
		if r.hash != nil {
			_, _ = r.hash.Write(b[:n])
		}
	}
	if err == io.EOF {
		if r.read != r.expected {
			err = io.ErrUnexpectedEOF
		} else if r.crc != nil && r.hash.Sum32() != *r.crc {
			err = rardecode.ErrBadFileChecksum
		}
	}
	r.err = err
	return n, err
}

type rarEntryRecord struct {
	file         *rardecode.File
	meta         *rarBlockMeta
	archiveIndex int // 0-based index in rardecode.List / Reader.Next order
}

type rarArchiveEntry struct {
	archive *rarArchive
	rec     rarEntryRecord
	name    string
}

func (e *rarArchiveEntry) holdsNothing() bool {
	f := e.rec.file
	return !f.UnKnownSize && f.UnPackedSize == 0 && f.PackedSize == 0
}

func (e *rarArchiveEntry) contentSize() int64 {
	if e.rec.file.UnKnownSize || e.rec.file.UnPackedSize < 0 {
		return 0
	}
	return e.rec.file.UnPackedSize
}

func (e *rarArchiveEntry) hasDirectRawAccess() bool {
	m := e.rec.meta
	if m == nil || m.multiBlock || m.encrypted || e.rec.file.Encrypted {
		return false
	}
	if m.packedSize != e.rec.file.PackedSize || m.dataOffset < 0 || m.packedSize < 0 {
		return false
	}
	return m.dataOffset <= e.archive.size && m.packedSize <= e.archive.size-m.dataOffset
}

func (e *rarArchiveEntry) isStoredDirect() bool {
	if !e.hasDirectRawAccess() || !e.rec.meta.stored || e.rec.file.Solid || e.rec.file.UnKnownSize {
		return false
	}
	return e.rec.file.UnPackedSize == e.rec.meta.packedSize
}

func (e *rarArchiveEntry) hasRawFileAccess() bool {
	return e.archive.path != "" && e.archive.fileInfo != nil && e.hasDirectRawAccess()
}

func (e *rarArchiveEntry) checkSizes() error {
	f := e.rec.file
	if f.PackedSize < 0 {
		return errors.Wrapf(rardecode.ErrCorruptFileHeader, "%s: negative packed size %d", f.Name, f.PackedSize)
	}
	if !f.UnKnownSize && f.UnPackedSize < 0 {
		return errors.Wrapf(rardecode.ErrCorruptFileHeader, "%s: negative unpacked size %d", f.Name, f.UnPackedSize)
	}
	if e.archive.size > 0 && f.PackedSize > e.archive.size {
		return errors.Wrapf(rardecode.ErrCorruptFileHeader, "%s: packed size %d larger than the archive", f.Name, f.PackedSize)
	}
	if e.rec.meta != nil && e.rec.meta.stored && !f.Encrypted && !e.rec.meta.encrypted && !f.UnKnownSize && f.UnPackedSize != f.PackedSize {
		return errors.Wrapf(rardecode.ErrCorruptFileHeader, "%s: stored entry of %d bytes declared as %d bytes", f.Name, f.PackedSize, f.UnPackedSize)
	}
	if f.Encrypted && e.archive.password == "" && !e.holdsNothing() {
		return rardecode.ErrArchivedFileEncrypted
	}
	return nil
}

// Stable implements StableEntry: local RAR archives read from the file handle
// opened at Open time, even if the path is later replaced.
func (e *rarArchiveEntry) Stable() bool {
	return e.archive.path != "" && e.archive.fileInfo != nil
}

func (e *rarArchiveEntry) Path() string {
	return e.name
}

func (e *rarArchiveEntry) Length() uint64 {
	if e.rec.file.UnKnownSize || e.rec.file.UnPackedSize < 0 {
		return 0
	}
	return uint64(e.rec.file.UnPackedSize)
}

func (e *rarArchiveEntry) CompressedLength() uint64 {
	if e.rec.meta != nil && e.rec.meta.stored {
		return 0
	}
	if e.rec.file.PackedSize <= 0 {
		return 0
	}
	return uint64(e.rec.file.PackedSize)
}

func (e *rarArchiveEntry) CRC32Checksum() *uint32 {
	if e.rec.meta != nil && e.rec.meta.crc32 != nil {
		c := *e.rec.meta.crc32
		return &c
	}
	return nil
}

func (e *rarArchiveEntry) CompressedAs(compressionMethod CompressionMethod) bool {
	switch compressionMethod {
	case CompressionMethodStore:
		return e.rec.meta != nil && e.rec.meta.stored
	case CompressionMethodRAR:
		if e.rec.meta != nil {
			return !e.rec.meta.stored
		}
		return !e.holdsNothing()
	default:
		return false
	}
}

func (e *rarArchiveEntry) Read(start int64, end int64) ([]byte, error) {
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
	unknownSize := e.rec.file.UnKnownSize
	var size int64
	if !unknownSize {
		size = e.contentSize()
		if !whole {
			if start >= size {
				return []byte{}, nil
			}
			end = min(end, size-1)
			whole = start == 0 && end == size-1
		}
	}

	// Fast path for stored, unencrypted, non-solid entries with known offset.
	if e.isStoredDirect() {
		if whole {
			var h hash.Hash32
			if e.rec.meta.crc32 != nil {
				h = crc32.NewIEEE()
			}
			r := &rarChecksumReader{
				r:        io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset, size),
				expected: uint64(size),
				crc:      e.rec.meta.crc32,
				hash:     h,
			}
			data, err := readWhole(r, uint64(size))
			if err == nil {
				err = checkEndWithErr(r, rardecode.ErrInvalidFileBlock)
			}
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			if err != nil {
				return nil, err
			}
			return data, nil
		}
		length := end - start + 1
		sec := io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset+start, length)
		return readWhole(sec, uint64(length))
	}

	// Solid entries must be read through the archive's sequential solid reader.
	if e.rec.file.Solid {
		return e.archive.readSolid(e.rec.archiveIndex, start, end, whole, unknownSize, size)
	}

	// Non-solid compressed (or encrypted / header-encrypted) entry.
	rc, err := e.rec.file.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()

	return readFromRARStream(rc, start, end, whole, unknownSize, size)
}

func (e *rarArchiveEntry) Stream(w io.Writer, start int64, end int64) (int64, error) {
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

	whole := start == 0 && end == 0
	unknownSize := e.rec.file.UnKnownSize
	var size int64
	if !unknownSize {
		size = e.contentSize()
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
	}

	// For ranged reads of stored unencrypted entries on disk, stream directly
	// from a fresh *os.File handle to preserve kernel sendfile fast paths.
	if !whole && e.isStoredDirect() && e.hasRawFileAccess() {
		length := min(byterange.Length(start, end), size-start)
		if n, err, handled := streamRawFromLocalFile(e.archive.path, e.archive.fileInfo, e.rec.meta.dataOffset, start, length, w); handled {
			return n, err
		}
	}

	// Fast path for stored unencrypted entries via io.ReaderAt.
	if e.isStoredDirect() {
		bufferSize := smallCopyBufferSize
		if e.archive.minimizeReads {
			bufferSize = streamCopyBufferSize
		}
		if whole {
			var h hash.Hash32
			if e.rec.meta.crc32 != nil {
				h = crc32.NewIEEE()
			}
			r := &rarChecksumReader{
				r:        io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset, size),
				expected: uint64(size),
				crc:      e.rec.meta.crc32,
				hash:     h,
			}
			n, err := copyRange(w, r, size, bufferSize)
			switch err {
			case io.EOF:
				err = io.ErrUnexpectedEOF
			case nil:
				err = checkEndWithErr(r, rardecode.ErrInvalidFileBlock)
			}
			return n, err
		}
		length := end - start + 1
		sec := io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset+start, length)
		n, err := copyRange(w, sec, length, bufferSize)
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	}

	// Solid entries stream through the archive's sequential solid cursor.
	if e.rec.file.Solid {
		return e.archive.streamSolid(w, e.rec.archiveIndex, start, end, whole, unknownSize, size)
	}

	rc, err := e.rec.file.Open()
	if err != nil {
		return -1, err
	}
	defer func() { _ = rc.Close() }()

	return streamFromRARStream(w, rc, start, end, whole, unknownSize, size)
}

func (e *rarArchiveEntry) StreamCompressed(w io.Writer) (int64, error) {
	if e.rec.meta != nil && e.rec.meta.stored {
		return -1, errors.New("not a compressed resource")
	}
	if e.rec.file.Solid {
		return -1, errors.New("raw compressed stream not supported for solid RAR entry")
	}
	if !e.hasDirectRawAccess() {
		return -1, errors.New("raw compressed stream not available for RAR entry")
	}
	if err := e.checkSizes(); err != nil {
		return -1, err
	}
	if e.hasRawFileAccess() {
		if n, err, handled := streamRawFromLocalFile(e.archive.path, e.archive.fileInfo, e.rec.meta.dataOffset, 0, e.rec.meta.packedSize, w); handled {
			return n, err
		}
	}
	sec := io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset, e.rec.meta.packedSize)
	bufferSize := smallCopyBufferSize
	if e.archive.minimizeReads {
		bufferSize = streamCopyBufferSize
	}
	n, err := copyRange(w, sec, e.rec.meta.packedSize, bufferSize)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (e *rarArchiveEntry) StreamCompressedGzip(w io.Writer) (int64, error) {
	return -1, errors.New("not a deflate-compressed resource")
}

func (e *rarArchiveEntry) ReadCompressed() ([]byte, error) {
	if e.rec.meta != nil && e.rec.meta.stored {
		return nil, errors.New("not a compressed resource")
	}
	if e.rec.file.Solid {
		return nil, errors.New("raw compressed read not supported for solid RAR entry")
	}
	if !e.hasDirectRawAccess() {
		return nil, errors.New("raw compressed read not available for RAR entry")
	}
	if err := e.checkSizes(); err != nil {
		return nil, err
	}
	sec := io.NewSectionReader(e.archive.ra, e.rec.meta.dataOffset, e.rec.meta.packedSize)
	return readWhole(sec, uint64(e.rec.meta.packedSize))
}

func (e *rarArchiveEntry) ReadCompressedGzip() ([]byte, error) {
	return nil, errors.New("not a deflate-compressed resource")
}

func readFromRARStream(r io.Reader, start, end int64, whole, unknownSize bool, size int64) ([]byte, error) {
	if unknownSize {
		if whole {
			return io.ReadAll(r)
		}
		if start > 0 {
			if err := skipStream(r, start); err != nil {
				if err == io.EOF {
					return []byte{}, nil
				}
				return nil, err
			}
		}
		length := end - start + 1
		data, err := io.ReadAll(io.LimitReader(r, length))
		if err != nil {
			return nil, err
		}
		return data, nil
	}

	if whole {
		data, err := readWhole(r, uint64(size))
		if err == nil {
			err = checkEndWithErr(r, rardecode.ErrInvalidFileBlock)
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
		if err := skipStream(r, start); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
	return readWhole(r, uint64(end-start+1))
}

func streamFromRARStream(w io.Writer, r io.Reader, start, end int64, whole, unknownSize bool, size int64) (int64, error) {
	if unknownSize {
		if whole {
			return io.Copy(w, r)
		}
		if start > 0 {
			if err := skipStream(r, start); err != nil {
				if err == io.EOF {
					return 0, nil
				}
				return -1, err
			}
		}
		return io.CopyN(w, r, end-start+1)
	}

	if whole {
		n, err := copyRange(w, r, size, smallCopyBufferSize)
		switch err {
		case io.EOF:
			err = io.ErrUnexpectedEOF
		case nil:
			err = checkEndWithErr(r, rardecode.ErrInvalidFileBlock)
		}
		return n, err
	}
	if start > 0 {
		if err := skipStream(r, start); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return -1, err
		}
	}
	n, err := copyRange(w, r, end-start+1, smallCopyBufferSize)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func skipStream(r io.Reader, n int64) error {
	if skr, ok := r.(io.Seeker); ok {
		_, err := skr.Seek(n, io.SeekStart)
		return err
	}
	_, err := io.CopyN(io.Discard, r, n)
	return err
}

type rarArchive struct {
	ra            io.ReaderAt
	size          int64
	closer        func() error
	closeOnce     sync.Once
	minimizeReads bool
	password      string
	maxDictSize   int64

	path     string
	fileInfo fs.FileInfo

	decodeName  func(string) string
	decodeNames func([]string) []string

	files []*rardecode.File
	metas []rarBlockMeta

	indexOnce sync.Once
	paths     []string
	nameIndex map[string]rarEntryRecord
	spellings map[string]string

	cachedEntries sync.Map

	// Sequential cursor for solid entries so forward reads run in O(N) total
	// decompression work instead of rewinding on every entry.
	solidMu     sync.Mutex
	solidReader *rardecode.Reader
	solidIdx    int
	solidOff    int64
	solidErr    bool
}

func (a *rarArchive) solidReaderOptions() []rardecode.Option {
	opts := []rardecode.Option{
		rardecode.MaxDictionarySize(a.maxDictSize),
	}
	if a.password != "" {
		opts = append(opts, rardecode.Password(a.password))
	}
	if a.minimizeReads {
		opts = append(opts, rardecode.BufferSize(64<<10))
	}
	return opts
}

func (a *rarArchive) positionSolidLocked(targetIdx int, start int64) error {
	needReset := a.solidReader == nil || a.solidErr || targetIdx < a.solidIdx || (targetIdx == a.solidIdx && start < a.solidOff)
	if needReset {
		rdr, err := rardecode.NewReader(io.NewSectionReader(a.ra, 0, a.size), a.solidReaderOptions()...)
		if err != nil {
			a.solidReader = nil
			a.solidIdx = -1
			a.solidOff = 0
			a.solidErr = true
			return err
		}
		a.solidReader = rdr
		a.solidIdx = -1
		a.solidOff = 0
		a.solidErr = false
	}

	for a.solidIdx < targetIdx {
		if _, err := a.solidReader.Next(); err != nil {
			a.solidErr = true
			return err
		}
		a.solidIdx++
		a.solidOff = 0
	}

	if start > a.solidOff {
		skip := start - a.solidOff
		n, err := io.CopyN(io.Discard, a.solidReader, skip)
		a.solidOff += n
		if err != nil {
			a.solidErr = true
			return err
		}
	}
	return nil
}

func (a *rarArchive) readSolid(targetIdx int, start, end int64, whole, unknownSize bool, size int64) ([]byte, error) {
	a.solidMu.Lock()
	defer a.solidMu.Unlock()

	if err := a.positionSolidLocked(targetIdx, start); err != nil {
		if err == io.EOF {
			if unknownSize && !whole {
				return []byte{}, nil
			}
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}

	if unknownSize {
		if whole {
			data, err := io.ReadAll(a.solidReader)
			a.solidOff += int64(len(data))
			if err != nil {
				a.solidErr = true
				return nil, err
			}
			return data, nil
		}
		length := end - start + 1
		data, err := io.ReadAll(io.LimitReader(a.solidReader, length))
		a.solidOff += int64(len(data))
		if err != nil {
			a.solidErr = true
			return nil, err
		}
		return data, nil
	}

	if whole {
		data, err := readWhole(a.solidReader, uint64(size))
		a.solidOff += int64(len(data))
		if err == nil {
			err = checkEndWithErr(a.solidReader, rardecode.ErrInvalidFileBlock)
		}
		if err != nil {
			a.solidErr = true
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		return data, nil
	}

	length := uint64(end - start + 1)
	data, err := readWhole(a.solidReader, length)
	a.solidOff += int64(len(data))
	if err != nil {
		a.solidErr = true
		return nil, err
	}
	return data, nil
}

func (a *rarArchive) streamSolid(w io.Writer, targetIdx int, start, end int64, whole, unknownSize bool, size int64) (int64, error) {
	a.solidMu.Lock()
	defer a.solidMu.Unlock()

	if err := a.positionSolidLocked(targetIdx, start); err != nil {
		if err == io.EOF {
			if unknownSize && !whole {
				return 0, nil
			}
			return -1, io.ErrUnexpectedEOF
		}
		return -1, err
	}

	if unknownSize {
		if whole {
			n, err := io.Copy(w, a.solidReader)
			a.solidOff += n
			if err != nil {
				a.solidErr = true
			}
			return n, err
		}
		n, err := io.CopyN(w, a.solidReader, end-start+1)
		a.solidOff += n
		if err != nil && err != io.EOF {
			a.solidErr = true
			return n, err
		}
		return n, nil
	}

	if whole {
		n, err := copyRange(w, a.solidReader, size, smallCopyBufferSize)
		a.solidOff += n
		switch err {
		case io.EOF:
			a.solidErr = true
			err = io.ErrUnexpectedEOF
		case nil:
			err = checkEndWithErr(a.solidReader, rardecode.ErrInvalidFileBlock)
			if err != nil {
				a.solidErr = true
			}
		default:
			a.solidErr = true
		}
		return n, err
	}

	n, err := copyRange(w, a.solidReader, end-start+1, smallCopyBufferSize)
	a.solidOff += n
	if err == io.EOF {
		a.solidErr = true
		err = io.ErrUnexpectedEOF
	} else if err != nil {
		a.solidErr = true
	}
	return n, err
}

func isRARDirectoryOrLink(f *rardecode.File) bool {
	if f.IsDir || strings.HasSuffix(f.Name, "/") || strings.HasSuffix(f.Name, "\\") {
		return true
	}
	if f.LinkType != rardecode.LinkTypeNone || f.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	return false
}

func (a *rarArchive) decodedNames() []string {
	files := a.files
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = strings.ReplaceAll(f.Name, "\\", "/")
	}
	isNonUTF8 := func(i int) bool {
		if len(a.metas) == len(files) && a.metas[i].nonUTF8 {
			return true
		}
		return !utf8.ValidString(names[i])
	}

	if a.decodeNames != nil {
		var nonUTF8 []string
		var idxs []int
		for i := range files {
			if isNonUTF8(i) {
				nonUTF8 = append(nonUTF8, names[i])
				idxs = append(idxs, i)
			}
		}
		if len(nonUTF8) > 0 {
			decoded := a.decodeNames(nonUTF8)
			if len(decoded) == len(nonUTF8) {
				for j, idx := range idxs {
					names[idx] = strings.ReplaceAll(decoded[j], "\\", "/")
				}
			}
		}
		return names
	}
	if a.decodeName != nil {
		for i := range files {
			if isNonUTF8(i) {
				names[i] = strings.ReplaceAll(a.decodeName(names[i]), "\\", "/")
			}
		}
	}
	return names
}

func rarEntryPath(f *rardecode.File, name string) (p string, rewritten bool) {
	if isRARDirectoryOrLink(f) {
		return "", false
	}
	if !utf8.ValidString(name) {
		name, _ = charmap.CodePage437.NewDecoder().String(name)
	}
	p, cleaned := pathOf(name)
	if !fs.ValidPath(p) {
		return "", false
	}
	orig := strings.ReplaceAll(f.Name, "\\", "/")
	return p, name != orig || p != cleaned
}

func (a *rarArchive) buildIndex() {
	files := a.files
	decoded := a.decodedNames()

	resolved := make([]string, len(files))
	rewritten := make([]bool, len(files))
	var genuine map[string]struct{}

	for i, f := range files {
		p, rw := rarEntryPath(f, decoded[i])
		resolved[i], rewritten[i] = p, rw
		if p != "" && !rw {
			if genuine == nil {
				genuine = make(map[string]struct{}, len(files))
			}
			genuine[p] = struct{}{}
		}
	}

	hasMetas := len(a.metas) == len(files)
	nameIndex := make(map[string]rarEntryRecord, len(files))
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

		var meta *rarBlockMeta
		if hasMetas {
			m := a.metas[i]
			if m.packedSize == f.PackedSize {
				if f.Encrypted {
					m.encrypted = true
				}
				meta = &m
			}
		}

		nameIndex[p] = rarEntryRecord{
			file:         f,
			meta:         meta,
			archiveIndex: i,
		}
		paths = append(paths, p)
		if rewritten[i] {
			orig := strings.ReplaceAll(f.Name, "\\", "/")
			if rawP, _ := pathOf(orig); rawP != "" && rawP != p {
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

func (a *rarArchive) wrap(cleanPath string, rec rarEntryRecord) *rarArchiveEntry {
	if e, ok := a.cachedEntries.Load(cleanPath); ok {
		return e.(*rarArchiveEntry)
	}
	entry := &rarArchiveEntry{
		archive: a,
		rec:     rec,
		name:    cleanPath,
	}
	actual, _ := a.cachedEntries.LoadOrStore(cleanPath, entry)
	return actual.(*rarArchiveEntry)
}

// Close implements Archive.
func (a *rarArchive) Close() {
	a.closeOnce.Do(func() {
		a.solidMu.Lock()
		a.solidReader = nil
		a.solidIdx = -1
		a.solidOff = 0
		a.solidMu.Unlock()
		if a.closer != nil {
			_ = a.closer()
		}
	})
}

// Entries implements Archive.
func (a *rarArchive) Entries() []Entry {
	a.indexOnce.Do(a.buildIndex)
	entries := make([]Entry, len(a.paths))
	for i, p := range a.paths {
		entries[i] = a.wrap(p, a.nameIndex[p])
	}
	return entries
}

// WalkEntries implements [EntriesWalker].
func (a *rarArchive) WalkEntries(ctx context.Context, fn func(Entry) error) error {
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

// Entry implements Archive.
func (a *rarArchive) Entry(p string) (Entry, error) {
	if !validLookupPath(p) {
		return nil, fs.ErrNotExist
	}
	cpath := path.Clean(p)

	if aentry, ok := a.cachedEntries.Load(cpath); ok {
		return aentry.(Entry), nil
	}

	a.indexOnce.Do(a.buildIndex)
	if rec, ok := a.nameIndex[cpath]; ok {
		return a.wrap(cpath, rec), nil
	}
	if canon, ok := a.spellings[cpath]; ok {
		return a.wrap(canon, a.nameIndex[canon]), nil
	}
	return nil, fs.ErrNotExist
}

func newRARArchive(ra io.ReaderAt, size int64, closer func() error, config RARArchiveConfig) (*rarArchive, error) {
	if ra == nil {
		return nil, errors.New("archive is nil")
	}
	if size < 0 {
		return nil, errors.New("invalid archive size")
	}

	maxDict := config.MaxDictionarySize
	if maxDict <= 0 {
		maxDict = DefaultRARMaxDictionarySize
	}
	if maxDict > rardecode.DefaultMaxDictionarySize {
		maxDict = rardecode.DefaultMaxDictionarySize
	}

	opts := []rardecode.Option{
		rardecode.FileSystem(singleFileFS{ra: ra, size: size}),
		rardecode.MaxDictionarySize(maxDict),
	}
	if config.Password != "" {
		opts = append(opts, rardecode.Password(config.Password))
	}
	if config.MinimizeReads {
		opts = append(opts, rardecode.BufferSize(64<<10))
	}

	files, err := rardecode.List(virtualRARName, opts...)
	if err != nil {
		return nil, err
	}

	metas, ok := scanRARHeaders(ra, size)
	if !ok || len(metas) != len(files) {
		metas = nil
	}

	return &rarArchive{
		ra:            ra,
		size:          size,
		closer:        closer,
		minimizeReads: config.MinimizeReads,
		password:      config.Password,
		maxDictSize:   maxDict,
		path:          config.Path,
		fileInfo:      config.FileInfo,
		decodeName:    config.DecodeName,
		decodeNames:   config.DecodeNames,
		files:         files,
		metas:         metas,
		solidIdx:      -1,
	}, nil
}

// NewRARArchiveWithConfig opens a RAR archive read from ra with the given config.
func NewRARArchiveWithConfig(ra io.ReaderAt, size int64, closer func() error, config RARArchiveConfig) (Archive, error) {
	return newRARArchive(ra, size, closer, config)
}

// NewRARArchive opens a RAR archive read from ra with default options.
func NewRARArchive(ra io.ReaderAt, size int64, closer func() error, minimizeReads bool) (Archive, error) {
	return newRARArchive(ra, size, closer, RARArchiveConfig{
		MinimizeReads: minimizeReads,
	})
}

type rarArchiveFactory struct {
	options *RAROptions
}

func (e rarArchiveFactory) config(password string) RARArchiveConfig {
	var cfg RARArchiveConfig
	if e.options != nil {
		cfg.RAROptions = *e.options
	}
	cfg.Password = password
	return cfg
}

func (e rarArchiveFactory) Open(filepath string, password string) (Archive, error) {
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

func (e rarArchiveFactory) openFile(f *os.File, fi fs.FileInfo, filepath string, password string) (Archive, error) {
	cfg := e.config(password)
	cfg.Path = filepath
	cfg.FileInfo = fi
	a, err := newRARArchive(f, fi.Size(), f.Close, cfg)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return a, nil
}

func (e rarArchiveFactory) OpenBytes(data []byte, password string) (Archive, error) {
	return newRARArchive(bytes.NewReader(data), int64(len(data)), func() error { return nil }, e.config(password))
}

func (e rarArchiveFactory) OpenReader(reader ReaderAtCloser, size int64, password string, minimizeReads bool) (Archive, error) {
	cfg := e.config(password)
	cfg.MinimizeReads = minimizeReads
	return newRARArchive(reader, size, reader.Close, cfg)
}

// IsRAR reports whether a is a RAR archive opened by this package.
func IsRAR(a Archive) bool {
	_, ok := a.(*rarArchive)
	return ok
}

// Ensure compile-time interface conformance.
var (
	_ Archive       = (*rarArchive)(nil)
	_ EntriesWalker = (*rarArchive)(nil)
	_ Entry         = (*rarArchiveEntry)(nil)
	_ StableEntry   = (*rarArchiveEntry)(nil)
)
