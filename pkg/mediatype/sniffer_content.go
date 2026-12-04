package mediatype

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/util/url"
)

type SnifferContent interface {
	Read() []byte
	Stream() io.Reader
}

// Used to sniff a local file.
type SnifferFileContent struct {
	file   fs.File
	name   *string
	buffer []byte
}

// The returned pointer must be shared by every reader of the content: for a file which
// is not an [io.ReadSeeker], the content is buffered on first read, and a copy would
// lose the buffer while the underlying file is already drained.
func NewSnifferFileContent(file fs.File) *SnifferFileContent {
	return &SnifferFileContent{file: file}
}

const MaxReadSize = 5 * 1024 * 1024 // 5MB

// Read implements SnifferContent
func (s *SnifferFileContent) Read() []byte {
	info, err := s.file.Stat()
	if err != nil {
		return nil
	}
	if info.Size() > MaxReadSize {
		return nil
	}

	if of, ok := s.file.(io.ReadSeeker); ok {
		_, _ = of.Seek(0, io.SeekStart)
		data := make([]byte, info.Size())
		if _, err := io.ReadFull(s.file, data); err != nil {
			return nil
		}
		return data
	} else {
		if s.buffer == nil {
			s.buffer = make([]byte, info.Size())
			_, _ = io.ReadFull(s.file, s.buffer)
		}
		return s.buffer
	}
}

// Stream implements SnifferContent
func (s *SnifferFileContent) Stream() io.Reader {
	if rs, ok := s.file.(io.ReadSeeker); ok {
		_, _ = rs.Seek(0, io.SeekStart)
		return bufio.NewReader(rs)
	}
	if r := s.Read(); r != nil {
		return bytes.NewReader(r)
	}
	return nil
}

type readerAtNopCloser struct {
	io.ReaderAt
}

func (readerAtNopCloser) Close() error { return nil }

var errNotAnArchive = errors.New("not an archive")

func (s *SnifferFileContent) openArchive(ctx context.Context, factory archive.ArchiveFactory) (archive.Archive, error) {
	if s.file == nil {
		return nil, errNotAnArchive
	}
	info, err := s.file.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		if _, ok := s.file.(*os.File); !ok {
			return nil, errNotAnArchive
		}
		u, err := url.FromFilepath(s.Name())
		if err != nil {
			return nil, err
		}
		return factory.Open(ctx, u, "")
	}
	if ra, ok := s.file.(io.ReaderAt); ok && info.Mode().IsRegular() {
		return factory.OpenReader(ctx, readerAtNopCloser{ra}, info.Size(), "", false)
	}
	data := s.Read()
	if data == nil {
		return nil, errNotAnArchive
	}
	return factory.OpenBytes(ctx, data, "")
}

func (s *SnifferFileContent) Name() string {
	if s.name != nil {
		return *s.name
	}

	if of, ok := s.file.(*os.File); ok {
		name := of.Name()
		s.name = &name
		return name
	} else {
		info, err := s.file.Stat()
		if err != nil {
			return ""
		}
		name := info.Name()
		s.name = &name
		return name
	}
}

// Used to sniff a byte array.
type SnifferBytesContent struct {
	bytes  []byte
	prefix bool
}

func NewSnifferBytesContent(bytes []byte) SnifferBytesContent {
	return SnifferBytesContent{bytes: bytes}
}

// Read implements SnifferContent
func (s SnifferBytesContent) Read() []byte {
	return s.bytes
}

// Stream implements SnifferContent
func (s SnifferBytesContent) Stream() io.Reader {
	return bytes.NewReader(s.bytes)
}

// TODO SnifferUriContent equivalent
