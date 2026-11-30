package audio

import (
	"encoding/binary"
	"strconv"
	"strings"

	"github.com/dhowden/tag"
)

func mp4Tags(moov mp4Box) *audioTags {
	meta := moov.child("udta").child("meta")
	if meta.res == nil {
		meta = moov.child("meta")
	}
	if meta.end-meta.start < 4 {
		return nil
	}
	meta.start += 4 // FullBox version and flags
	t := &audioTags{}
	var albumSort, titleSort string
	var longDescription, shortDescription, storeDescription string
	for name, item := range meta.child("ilst").children() {
		var dst *string
		switch name {
		case "plID":
			dst = &t.ITunesAlbumID
		case "atID":
			dst = &t.ITunesArtistID
		case "cmID":
			dst = &t.ITunesComposerID
		}
		if dst != nil {
			if id := iTunesID(item.child("data").payload(16)); id != "" {
				*dst = id
			}
			continue
		}
		if name == "----" {
			domain := item.child("mean").payload(256)
			if len(domain) < 4 {
				continue
			}
			switch string(domain[4:]) {
			case "com.apple.iTunes", "com.mixedinkey.mixedinkey", "com.serato.dj":
			default:
				continue
			}
			field := item.child("name").payload(256)
			if len(field) < 4 {
				continue
			}
			switch strings.ToLower(string(field[4:])) {
			case "description":
				dst = &t.Comment
			case "author":
				dst = &t.Author
			case "narrator":
				dst = &t.Narrator
			case "publisher":
				dst = &t.Publisher
			case "subtitle":
				dst = &t.Subtitle
			default:
				continue
			}
		} else {
			switch name {
			case "\xa9nam":
				dst = &t.Title
			case "\xa9alb":
				dst = &t.Album
			case "\xa9ART", "\xa9art":
				dst = &t.Artist
			case "aART":
				dst = &t.AlbumArtist
			case "\xa9wrt":
				dst = &t.Composer
			case "\xa9aut", "auth":
				dst = &t.Author
			case "\xa9nrt":
				dst = &t.Narrator
			case "\xa9pub":
				dst = &t.Publisher
			case "\xa9st3":
				dst = &t.Subtitle
			case "\xa9gen":
				dst = &t.Genre
			case "\xa9cmt":
				dst = &t.Comment
			case "ldes":
				dst = &longDescription
			case "desc", "dscp", "\xa9des":
				dst = &shortDescription
			case "sdes":
				dst = &storeDescription
			case "soal":
				dst = &albumSort
			case "sonm":
				dst = &titleSort
			case "covr":
				b := item.child("data").payload(maxTagBytes + 8)
				if len(b) > 8 {
					t.Picture = &tag.Picture{Data: b[8:]}
				}
				continue
			default:
				continue
			}
		}
		b := item.child("data").payload(maxTagText + 8)
		if len(b) >= 8 && binary.BigEndian.Uint32(b[:4]) == 1 {
			if v := strings.TrimSpace(string(b[8:])); v != "" {
				*dst = v
			}
		}
	}
	t.Comment = firstNonEmpty(longDescription, shortDescription, storeDescription, t.Comment)
	if t.Album != "" {
		t.SortTitle = albumSort
	} else {
		t.SortTitle = titleSort
	}
	return t
}

// An iTunes data atom starts with its type and locale. Store IDs are positive
// big-endian integers and are kept as decimal strings to preserve 64-bit IDs.
func iTunesID(b []byte) string {
	switch len(b) {
	case 9, 10, 11, 12, 16: // 1, 2, 3, 4 or 8 value bytes
	default:
		return ""
	}
	switch binary.BigEndian.Uint32(b) {
	case 0, 22: // implicit or unsigned integer
	case 21: // signed integer
		if b[8]&0x80 != 0 {
			return ""
		}
	default:
		return ""
	}
	var id uint64
	for _, v := range b[8:] {
		id = id<<8 | uint64(v)
	}
	if id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}
