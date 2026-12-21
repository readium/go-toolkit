package archive

import (
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/pkg/errors"
)

// maxPreallocation is the size up to which a buffer receiving a whole entry
// is allocated at once, from the size the archive declares. Larger buffers
// grow as the content is read, so that memory follows the actual content.
const maxPreallocation = 64 << 20 // 64 MiB

// streamCopyBufferSize is the buffer size used when copying entry bytes to a
// writer. The underlying archive is read at this granularity, and for a remote
// archive each read can become its own range request — io.Copy's default 32KB
// buffer would turn a large stream into one remote request per 32KB. It is
// deliberately larger than the default remote range-cache threshold (1 MiB) so
// that streamed media blocks are not needlessly copied into the range cache.
const streamCopyBufferSize = 2 << 20 // 2 MiB

// smallCopyBufferSize is the buffer size used when copying entry bytes from a
// local file, memory, or a decompressor, where 2 MiB reads would only cost
// memory without reducing remote requests.
const smallCopyBufferSize = 32 << 10 // 32 KiB, io.Copy's

// readWhole reads exactly size bytes from r, allocating them at once only up
// to maxPreallocation and growing as content arrives beyond that.
func readWhole(r io.Reader, size uint64) ([]byte, error) {
	if size == 0 {
		return []byte{}, nil
	}
	initial := min(size, maxPreallocation)
	data := make([]byte, initial)
	if _, err := io.ReadFull(r, data); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	for uint64(len(data)) < size {
		step := min(uint64(len(data)), size-uint64(len(data)))
		if uint64(len(data))+step > uint64(math.MaxInt) {
			return nil, io.ErrUnexpectedEOF
		}
		next := make([]byte, uint64(len(data))+step)
		copy(next, data)
		if _, err := io.ReadFull(r, next[len(data):]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		data = next
	}
	return data, nil
}

// copyBufferSize bounds the copy buffer to the number of bytes actually being
// copied, so streaming a small entry doesn't allocate the full buffer.
func copyBufferSize(length int64, maxBuf int) int {
	if length <= 0 {
		return 1
	}
	if length < int64(maxBuf) {
		return int(length)
	}
	return maxBuf
}

// checkEndWithErr returns an error unless r, an entry read up to its declared
// length, ends there: a longer entry is invalid, and the checksum of an entry
// is only verified at its end, which the reads up to its length may not reach.
func checkEndWithErr(r io.Reader, formatErr error) error {
	var b [1]byte
	n, err := io.ReadFull(r, b[:])
	switch {
	case n > 0:
		return errors.Wrap(formatErr, "entry longer than it declares")
	case err == io.EOF:
		return nil
	default:
		return err
	}
}

// copyRange copies exactly length bytes from r to w using a full-sized read
// per iteration, following io.CopyN semantics (io.EOF when r ends early).
//
// It deliberately avoids io.Copy/io.CopyBuffer: those delegate to the
// destination's ReaderFrom when available (an http.ResponseWriter does), which
// reads the source in its own small chunks — and every read of a remote
// archive can be its own range request. io.ReadFull guarantees each iteration
// asks the underlying reader for the whole buffer at once.
func copyRange(w io.Writer, r io.Reader, length int64, maxBuf int) (int64, error) {
	if length <= 0 {
		return 0, nil
	}
	buf := make([]byte, copyBufferSize(length, maxBuf))
	var written int64
	for written < length {
		n := int64(len(buf))
		if rem := length - written; rem < n {
			n = rem
		}
		nr, rerr := io.ReadFull(r, buf[:n])
		if nr > 0 {
			nw, werr := w.Write(buf[:nr])
			written += int64(nw)
			if werr != nil {
				return written, werr
			}
			if int64(nw) < int64(nr) {
				return written, io.ErrShortWrite
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break // Source exhausted before the requested length
		}
		if rerr != nil {
			return written, rerr
		}
	}
	if written < length {
		return written, io.EOF
	}
	return written, nil
}

// streamRawFromLocalFile copies length raw bytes from a local archive file
// starting at offset+start straight from a fresh handle on filePath. The source
// reaching w is a bare *os.File (wrapped only by io.CopyN's *io.LimitedReader,
// which the runtime unwraps), so the kernel sendfile fast path is preserved
// when w is a network connection. handled is false when the fast path could
// not be attempted and the caller should fall back before writing anything,
// e.g. when the path of the archive names another file since it was opened:
// the offsets of the entry are only valid in the archive opened.
func streamRawFromLocalFile(filePath string, fileInfo fs.FileInfo, offset, start, length int64, w io.Writer) (n int64, err error, handled bool) {
	if filePath == "" || fileInfo == nil {
		return 0, nil, false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return 0, nil, false
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !os.SameFile(fileInfo, fi) {
		return 0, nil, false
	}
	if _, err := f.Seek(offset+start, io.SeekStart); err != nil {
		return 0, nil, false
	}
	n, err = io.CopyN(w, f, length)
	if err == io.EOF {
		// The archive is shorter than the entry it declares, e.g. because it
		// was truncated since it was opened.
		err = io.ErrUnexpectedEOF
	}
	return n, err, true
}

func pathOf(name string) (p string, cleaned string) {
	cleaned = path.Clean(name)
	s := name
	for {
		s = strings.TrimLeft(s, "/")
		if after, ok := strings.CutPrefix(s, "../"); ok {
			s = after
			continue
		}
		if s == ".." || s == "." {
			s = ""
		}
		break
	}
	if s == "" {
		return "", cleaned
	}
	p = path.Clean(s)
	for p == ".." || strings.HasPrefix(p, "../") {
		if p == ".." {
			return "", cleaned
		}
		p = strings.TrimPrefix(p, "../")
	}
	if p == "." || p == "/" || p == "" {
		return "", cleaned
	}
	return p, cleaned
}

func validLookupPath(p string) bool {
	if fs.ValidPath(p) {
		return true
	}
	if !utf8.ValidString(p) {
		return fs.ValidPath(strings.ToValidUTF8(p, string(utf8.RuneError)))
	}
	return false
}
