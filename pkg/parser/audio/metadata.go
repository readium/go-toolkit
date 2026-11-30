package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"strings"

	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
)

// audioTags holds the metadata extracted from a single audio file's tags
// (ID3, MP4 atoms, Vorbis comments, …).
type audioTags struct {
	Title            string
	Album            string
	Artist           string
	AlbumArtist      string
	Composer         string
	Author           string
	Narrator         string
	Publisher        string
	Subtitle         string
	SortTitle        string
	ITunesAlbumID    string
	ITunesArtistID   string
	ITunesComposerID string
	Genre            string
	Comment          string
	Picture          *tag.Picture
	Raw              map[string]any
}

// readAudioTags reads the embedded tags of an audio resource. It returns nil
// when no tags could be parsed (which is not an error: many audio files are
// untagged).
func readAudioTags(ctx context.Context, res fetcher.Resource, size int64) *audioTags {
	header := readRange(ctx, res, 0, 12)
	if len(header) < 10 {
		return nil
	}
	// Sequential metadata can be read even when a remote source omits its
	// length. The probe budget and short reads bound the scan in that case.
	end := size
	if end < 0 {
		end = math.MaxInt64
	}
	switch {
	case bytes.HasPrefix(header, []byte("fLaC")):
		return flacTags(ctx, res, end)
	case bytes.HasPrefix(header, []byte("OggS")):
		return oggTags(ctx, res, end)
	case string(header[4:8]) == "ftyp":
		root := mp4Box{ctx: ctx, res: res, end: end}
		return mp4Tags(root.child("moov"))
	case bytes.HasPrefix(header, []byte("ID3")):
		return id3Tags(ctx, res, 0, end)
	case bytes.HasPrefix(header, []byte("DSD ")):
		p := readRange(ctx, res, 20, 8)
		if len(p) == 8 && binary.LittleEndian.Uint64(p) < uint64(end) {
			return id3Tags(ctx, res, int64(binary.LittleEndian.Uint64(p)), end)
		}
		return nil
	}
	if size < 128 {
		return nil
	}
	m, err := tag.ReadID3v1Tags(bytes.NewReader(readRange(ctx, res, size-128, 128)))
	if err != nil {
		return nil
	}
	return tagsFromID3(m)
}

const (
	maxTagBytes = 8 << 20
	maxTagText  = 64 << 10
)

func tagsFromID3(m tag.Metadata) *audioTags {
	return &audioTags{
		Title:       strings.TrimSpace(m.Title()),
		Album:       strings.TrimSpace(m.Album()),
		Artist:      strings.TrimSpace(m.Artist()),
		AlbumArtist: strings.TrimSpace(m.AlbumArtist()),
		Composer:    strings.TrimSpace(m.Composer()),
		Genre:       strings.TrimSpace(m.Genre()),
		Comment:     strings.TrimSpace(m.Comment()),
		Picture:     m.Picture(),
	}
}

// applyTagsToMetadata enriches the publication metadata using the tags of the
// first audio file. Only fields that are present in the tags are set, so an
// untagged file leaves the manifest untouched.
//
// For audiobooks the album typically holds the book title while the per-track
// title holds the chapter name, so the album is preferred for the publication
// title.
func applyTagsToMetadata(m *manifest.Metadata, t *audioTags) {
	if t == nil {
		return
	}

	if title := firstNonEmpty(t.Album, t.Title); title != "" {
		m.LocalizedTitle = manifest.NewLocalizedStringFromString(title)
		if t.SortTitle != "" {
			sortAs := manifest.NewLocalizedStringFromString(t.SortTitle)
			m.LocalizedSortAs = &sortAs
		}
		if m.Type == "" {
			m.Type = "http://schema.org/Audiobook"
		}
	}
	const iTunesIDScheme = "https://itunes.apple.com"
	if t.ITunesAlbumID != "" {
		m.AltIdentifiers = append(m.AltIdentifiers, manifest.AltIdentifier{Scheme: iTunesIDScheme, Value: t.ITunesAlbumID})
	}
	if t.Subtitle != "" {
		subtitle := manifest.NewLocalizedStringFromString(t.Subtitle)
		m.LocalizedSubtitle = &subtitle
	}
	if t.Publisher != "" {
		m.Publishers = []manifest.Contributor{{LocalizedName: manifest.NewLocalizedStringFromString(t.Publisher)}}
	}

	author := firstNonEmpty(t.Author, t.Artist, t.Composer)
	if author != "" {
		contributor := manifest.Contributor{LocalizedName: manifest.NewLocalizedStringFromString(author)}
		var id string
		if author == t.Artist && t.ITunesArtistID != "" {
			id = t.ITunesArtistID
		} else if author == t.Composer && t.ITunesComposerID != "" {
			id = t.ITunesComposerID
		}
		if id != "" {
			contributor.AltIdentifier = []manifest.AltIdentifier{{Scheme: iTunesIDScheme, Value: id}}
		}
		m.Authors = []manifest.Contributor{contributor}
	}

	narrator := t.Narrator
	if narrator == "" && t.AlbumArtist != t.Artist && t.AlbumArtist != author {
		narrator = t.AlbumArtist
	}
	if narrator != "" {
		m.Narrators = []manifest.Contributor{{
			LocalizedName: manifest.NewLocalizedStringFromString(narrator),
		}}
	}

	if t.Comment != "" {
		m.Description = t.Comment
	}

	if t.Genre != "" {
		m.Subjects = []manifest.Subject{{
			LocalizedName: manifest.NewLocalizedStringFromString(t.Genre),
		}}
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
