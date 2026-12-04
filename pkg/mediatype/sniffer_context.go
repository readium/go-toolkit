package mediatype

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

type archiveKindsResult struct {
	comic bool
	audio bool
}

type contentMemo struct {
	mu sync.Mutex

	stringLoaded bool
	stringDoc    string
	stringErr    error

	xmlLoaded bool
	xmlDoc    *XMLNode

	rootLoaded bool
	rootElem   *xml.Name

	jsonLoaded bool
	jsonDoc    map[string]any

	kindsLoaded bool
	kinds       archiveKindsResult
	kindsOK     bool
}

// A companion type of [Sniffer] holding the type hints (file extensions, media types) and providing an access to the file content.
type SnifferContext struct {
	content        SnifferContent // Underlying content holder.
	mediaTypes     []string       // Media type hints.
	fileExtensions []string       // File extension hints.
	archiveFactory archive.ArchiveFactory

	// Memoized data
	memo                    *contentMemo
	_charset                encoding.Encoding
	_contentAsArchive       archive.Archive
	_contentAsArchiveErr    error
	_loadedContentAsArchive bool
	_ownsArchive            bool
}

func (s *SnifferContext) memoized() *contentMemo {
	if s.memo != nil {
		return s.memo
	}
	return &contentMemo{}
}

// Media type hints.
func (s SnifferContext) MediaTypes() []MediaType {
	marr := make([]MediaType, 0, len(s.mediaTypes))
	for _, mt := range s.mediaTypes {
		nmt, err := NewOfString(mt)
		if err == nil { // Only add if no error parsing
			marr = append(marr, nmt)
		}
	}
	return marr
}

// File extension hints.
func (s SnifferContext) FileExtensions() []string {
	arr := make([]string, len(s.fileExtensions))
	for i, v := range s.fileExtensions {
		arr[i] = strings.ToLower(v)
	}
	return arr
}

// Finds the first [Charset] declared in the media types' `charset` parameter.
func (s *SnifferContext) Charset() encoding.Encoding {
	if s._charset != nil {
		return s._charset // Memoized value
	}
	for _, mt := range s.MediaTypes() {
		cs := mt.Charset()
		if cs != nil {
			s._charset = cs
			return cs
		}
	}
	return nil
}

// Returns whether this context has any of the given file extensions, ignoring case.
func (s SnifferContext) HasFileExtension(fileExtensions ...string) bool {
	if len(s.fileExtensions) == 0 {
		return false
	}
	for _, want := range fileExtensions {
		for _, have := range s.fileExtensions {
			if strings.EqualFold(have, want) {
				return true
			}
		}
	}
	return false
}

// Returns whether this context has any of the given media type, ignoring case and extra parameters.
func (s SnifferContext) HasMediaType(mediaTypes ...string) bool {
	if len(s.mediaTypes) == 0 {
		return false
	}
	selfMediaTypes := s.MediaTypes()
	if len(selfMediaTypes) == 0 {
		return false
	}
	for _, rmt := range mediaTypes {
		nmt, err := NewOfString(rmt)
		if err == nil { // Only compare if no error parsing
			for _, mt := range selfMediaTypes {
				if nmt.Contains(&mt) {
					return true
				}
			}
		}
	}
	return false
}

// Returns whether this context has any media type with a one of the provided types (the first component of the media type).
func (s SnifferContext) HasMediaTypeWithType(types ...string) bool {
	selfMediaTypes := s.MediaTypes()
	for _, typ := range types {
		for _, mt := range selfMediaTypes {
			if mt.Type == typ {
				return true
			}
		}
	}
	return false
}

// Content as plain text.
// Extracts the charset parameter from the media type hints to figure out an encoding. Otherwise, UTF-8 is assumed.
func (s SnifferContext) ContentAsString() (string, error) {
	m := s.memoized()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.stringLoaded {
		m.stringLoaded = true
		if s.content == nil {
			m.stringErr = errors.New("no content has been loaded")
			return "", m.stringErr
		}
		raw := s.content.Read()
		if cs := s.Charset(); cs != nil {
			decoded, err := cs.NewDecoder().Bytes(raw)
			if err != nil {
				m.stringErr = err
				return "", err
			}
			m.stringDoc = string(decoded)
		} else {
			m.stringDoc = string(raw)
		}
	}
	return m.stringDoc, m.stringErr
}

func (s SnifferContext) beginsWithHTMLDoctype() bool {
	if s.content == nil {
		return false
	}
	if fc, ok := s.content.(*SnifferFileContent); ok {
		if fc.file == nil {
			return false
		}
		info, err := fc.file.Stat()
		if err != nil || info.Size() > MaxReadSize {
			return false
		}
	}
	stream := s.Stream()
	if stream == nil {
		return false
	}
	cs := s.Charset()
	if cs != nil {
		stream = transform.NewReader(stream, cs.NewDecoder())
	}
	br := bufio.NewReaderSize(stream, 4096)
	for {
		r, _, err := br.ReadRune()
		if err != nil {
			return false
		}
		if r == utf8.RuneError {
			// Check if raw byte wasn't space; non-space ends leading space scan
			return false
		}
		if unicode.IsSpace(r) {
			continue
		}
		_ = br.UnreadRune()
		break
	}
	var prefix [15]byte
	if _, err := io.ReadFull(br, prefix[:]); err != nil {
		return false
	}
	if !strings.EqualFold(string(prefix[:]), "<!doctype html>") {
		return false
	}
	if cs != nil {
		if _, err := io.Copy(io.Discard, br); err != nil {
			return false
		}
	}
	return true
}

type XMLNode struct {
	XMLName xml.Name
	Content []byte    `xml:",innerxml"`
	Nodes   []XMLNode `xml:",any"`
}

// Content as an XML document.
func (s SnifferContext) ContentAsXML() *XMLNode {
	m := s.memoized()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.xmlLoaded {
		m.xmlLoaded = true
		var n XMLNode
		stream := s.Stream()
		if stream == nil {
			return nil // No stream
		}
		err := xml.NewDecoder(io.LimitReader(stream, MaxDocumentSize)).Decode(&n)
		if err != nil {
			return nil
		}
		m.xmlDoc = &n
	}
	return m.xmlDoc
}

const maxXMLLeadingText = 4096

func (s SnifferContext) contentRootElement() *xml.Name {
	m := s.memoized()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootLoaded {
		m.rootLoaded = true
		stream := s.Stream()
		if stream == nil {
			return nil
		}
		br := bufio.NewReaderSize(io.LimitReader(stream, MaxDocumentSize), maxXMLLeadingText)
		peek, _ := br.Peek(maxXMLLeadingText)
		peek = bytes.TrimPrefix(peek, []byte("\xef\xbb\xbf"))
		if bytes.IndexByte(peek, '<') < 0 {
			return nil
		}
		dec := xml.NewDecoder(br)
		var root xml.Name
		depth := 0
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if depth == 0 {
					root = t.Name
				}
				depth++
			case xml.EndElement:
				depth--
				if depth == 0 {
					m.rootElem = &root
					return m.rootElem
				}
			}
		}
	}
	return m.rootElem
}

// Content as an Archive instance.
// The archive is opened once and memoized (both the handle and any error), so callers
// must not close it; it's released when the sniffing context is closed with [Close].
func (s *SnifferContext) ContentAsArchive(ctx context.Context) (archive.Archive, error) {
	if !s._loadedContentAsArchive {
		s._loadedContentAsArchive = true
		s._contentAsArchive, s._contentAsArchiveErr = s.openArchive(ctx)
		if s._contentAsArchive != nil {
			s._ownsArchive = true
		}
	}
	return s._contentAsArchive, s._contentAsArchiveErr
}

var errNoContent = errors.New("no content has been loaded")

func (s *SnifferContext) openArchive(ctx context.Context) (archive.Archive, error) {
	if s.content == nil {
		return nil, errNoContent
	}
	factory := s.archiveFactory
	if factory == nil {
		factory = archive.NewArchiveFactory()
	}
	switch content := s.content.(type) {
	case *SnifferFileContent:
		return content.openArchive(ctx, factory)
	case SnifferBytesContent:
		if content.prefix {
			return nil, errNotAnArchive
		}
		return factory.OpenBytes(ctx, content.bytes, "")
	default:
		return nil, errors.New("SnifferContent type does not support opening as an archive")
	}
}

// Close releases any resources opened while sniffing the content, such as the archive
// handle memoized by [ContentAsArchive] (which otherwise leaks its underlying file
// until garbage collection). Safe to call more than once. Accessing the archive after
// closing fails gracefully rather than returning a closed handle.
func (s *SnifferContext) Close() {
	if s._contentAsArchive != nil {
		if s._ownsArchive {
			s._contentAsArchive.Close()
		}
		s._contentAsArchive = nil
	}
	s._ownsArchive = false
	s._loadedContentAsArchive = true
	s._contentAsArchiveErr = errClosedSnifferContext
}

var errClosedSnifferContext = errors.New("the sniffing context is closed")

// MaxDocumentSize is the size limit of the documents decoded to sniff a media
// type: JSON content, and archive entries such as manifest.json. It is the
// size limit of the manifests the parsers read (manifest.MaxManifestSize),
// so that legitimate ones are recognized.
const MaxDocumentSize = extensions.MaxDocumentSize

// Content parsed as generic JSON interface. Content larger than
// MaxDocumentSize is not taken for JSON.
func (s SnifferContext) ContentAsJSON() map[string]any {
	m := s.memoized()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.jsonLoaded {
		m.jsonLoaded = true
		stream := s.Stream()
		if stream == nil {
			return nil // No stream
		}
		var jd map[string]any
		err := json.NewDecoder(io.LimitReader(stream, MaxDocumentSize)).Decode(&jd)
		if err != nil {
			return nil
		}
		m.jsonDoc = jd
	}
	return m.jsonDoc
}

func (s SnifferContext) archiveKinds(ctx context.Context) (archiveKindsResult, bool) {
	a, err := s.ContentAsArchive(ctx)
	if err != nil || a == nil {
		return archiveKindsResult{}, false
	}
	m := s.memoized()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.kindsLoaded {
		m.kindsLoaded = true
		m.kinds, m.kindsOK = classifyArchiveEntries(ctx, a)
	}
	return m.kinds, m.kindsOK
}

type archiveKindTracker struct {
	content map[string]struct{}
	allowed map[string]struct{}
	ignored string
	holds   bool
	refused bool
}

func (k *archiveKindTracker) look(p, ext string) {
	if k.refused || p == k.ignored {
		return
	}
	if _, ok := k.content[ext]; ok {
		k.holds = true
	} else if _, ok := k.allowed[ext]; !ok {
		_, k.refused = knownExtensionsSet()[ext]
	}
}

func classifyArchiveEntries(ctx context.Context, a archive.Archive) (archiveKindsResult, bool) {
	if ctx.Err() != nil {
		return archiveKindsResult{}, false
	}
	comic := archiveKindTracker{
		content: cbz_pictures,
		allowed: cbz_extensions,
		ignored: "index.html",
	}
	audio := archiveKindTracker{
		content: zab_audio,
		allowed: zab_extensions,
	}
	visit := func(zf archive.Entry) error {
		p := zf.Path()
		if extensions.IsHiddenOrThumbs(p) {
			return nil
		}
		fext := strings.ToLower(filepath.Ext(p))
		if len(fext) > 1 {
			fext = fext[1:]
		} else {
			fext = ""
		}
		comic.look(strings.ToLower(p), fext)
		audio.look(strings.ToLower(p), fext)
		if comic.refused && audio.refused {
			return fs.SkipAll
		}
		return nil
	}

	if walker, ok := a.(archive.EntriesWalker); ok {
		if err := walker.WalkEntries(ctx, visit); err != nil {
			return archiveKindsResult{}, false
		}
	} else if lister, ok := a.(archive.EntriesLister); ok {
		entries, err := lister.ListEntries()
		if err != nil {
			return archiveKindsResult{}, false
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return archiveKindsResult{}, false
			}
			if visit(e) == fs.SkipAll {
				break
			}
		}
	} else {
		for _, e := range a.Entries() {
			if ctx.Err() != nil {
				return archiveKindsResult{}, false
			}
			if visit(e) == fs.SkipAll {
				break
			}
		}
	}

	return archiveKindsResult{
		comic: comic.holds && !comic.refused,
		audio: audio.holds && !audio.refused,
	}, true
}

// Raw bytes stream of the content.
// A byte stream can be useful when sniffers only need to read a few bytes at the beginning of the file.
func (s SnifferContext) Stream() io.Reader {
	if s.content == nil {
		return nil
	}
	return s.content.Stream()
}

// Reads all the bytes or the given [range].
// It can be used to check a file signature, aka magic number. See https://en.wikipedia.org/wiki/List_of_file_signatures
// Warning: This ignores errors, and just returns nil
func (s SnifferContext) Read(start int64, end int64) []byte {
	if end <= start {
		return nil
	}
	if s.content == nil {
		return nil
	}
	stream := s.content.Stream()
	if stream == nil {
		return nil
	}
	if start == 0 && end == 0 {
		data, err := io.ReadAll(stream)
		if err != nil {
			return nil
		}
		return data
	}
	if start > 0 {
		_, err := io.CopyN(io.Discard, stream, start)
		if err != nil {
			return nil
		}
	}
	data := make([]byte, end-start+1)
	_, err := io.ReadFull(stream, data)
	if err != nil {
		return nil
	}
	return data
}

// Returns whether the content is a JSON object containing all of the given root keys.
func (s SnifferContext) ContainsJSONKeys(keys ...string) bool {
	if len(keys) == 0 {
		return false
	}
	js := s.ContentAsJSON()
	if js == nil {
		return false
	}
	for _, key := range keys {
		_, ok := js[key]
		if !ok {
			return false
		}
	}
	return true
}

// Returns whether an Archive entry exists in this file.
func (s *SnifferContext) ContainsArchiveEntryAt(ctx context.Context, path string) bool {
	a, err := s.ContentAsArchive(ctx)
	if err != nil {
		return false
	}
	_, err = a.Entry(path)
	return err == nil
}

// Returns the Archive entry data at the given [path] in this file, or nil
// when it can't be read or is larger than MaxDocumentSize, whatever size the
// entry declares.
func (s *SnifferContext) ReadArchiveEntryAt(ctx context.Context, path string) []byte {
	a, err := s.ContentAsArchive(ctx)
	if err != nil {
		return nil
	}
	f, err := a.Entry(path)
	if err != nil {
		return nil
	}
	w := &extensions.LimitedBuffer{Limit: MaxDocumentSize}
	if _, err := f.Stream(w, 0, 0); err != nil || w.Exceeded {
		return nil
	}
	if w.Bytes() == nil {
		return []byte{}
	}
	return w.Bytes()
}

func (s SnifferContext) ArchiveEntriesAllSatisfy() bool {
	panic("Not implemented!") // TODO think out the best go equivalent
}
