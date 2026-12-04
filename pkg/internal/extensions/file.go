package extensions

import (
	"strings"
)

// IsHiddenOrThumbs reports whether a file of a publication, given by its path
// in the publication, is of no interest to a reader, at any depth of the path:
// a hidden file or a file in a hidden folder (such as macOS's .DS_Store and
// AppleDouble ._ files), anything in a __MACOSX folder, and Windows' Thumbs.db.
// Backslashes separate folders too: some writers of ZIP archives name entries
// so, which the format doesn't allow, but which are folders on Windows.
func IsHiddenOrThumbs(filename string) bool {
	var segment string
	for rest, more := filename, true; more; {
		segment, rest, more = cutSegment(rest)
		if segment == "__MACOSX" || (strings.HasPrefix(segment, ".") && segment != "." && segment != "..") {
			return true
		}
	}
	return strings.EqualFold(segment, "Thumbs.db")
}

func cutSegment(path string) (segment string, rest string, more bool) {
	if i := strings.IndexAny(path, `/\`); i >= 0 {
		return path[:i], path[i+1:], true
	}
	return path, "", false
}
