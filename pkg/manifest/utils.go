package manifest

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/readium/go-toolkit/pkg/internal/extensions"
)

// setSearchLimit is the number of strings up to which a set is de-duplicated
// by a linear search, which allocates nothing and is the fastest for the few
// strings sets hold. Beyond, a map keeps the time linear.
const setSearchLimit = 16

func parseSliceOrString(value any, deduplicate bool) (result []string, err error) {
	switch v := value.(type) {
	case string:
		return []string{v}, nil
	case []any:
		for i, vv := range v {
			if _, ok := vv.(string); !ok {
				return nil, fmt.Errorf("object at position %d is not a string", i)
			}
		}
		if !deduplicate {
			result = make([]string, len(v))
			for i, vv := range v {
				result[i] = vv.(string)
			}
			return result, nil
		}
		result = make([]string, 0, min(len(v), setSearchLimit))
		var seen map[string]struct{}
		for _, vv := range v {
			str := vv.(string)
			if seen != nil {
				if _, ok := seen[str]; !ok {
					seen[str] = struct{}{}
					result = append(result, str)
				}
				continue
			}
			if len(result) < setSearchLimit {
				result = extensions.AddToSet(result, str)
				continue
			}
			if slices.Contains(result, str) {
				continue
			}
			seen = make(map[string]struct{}, setSearchLimit*2)
			for _, existing := range result {
				seen[existing] = struct{}{}
			}
			seen[str] = struct{}{}
			result = append(result, str)
		}
	}
	return result, nil
}

// countParsable returns the number of elements of a JSON array that may be
// parsed as an object given either as a string or as a JSON object with the
// member key, which it requires. Lists are sized by it rather than by their
// length: their elements may be anything, e.g. null, and the objects they are
// parsed into are larger than most of them.
func countParsable(list []any, key string) int {
	n := 0
	for _, entry := range list {
		switch e := entry.(type) {
		case string:
			n++
		case map[string]any:
			if e[key] != nil {
				n++
			}
		}
	}
	return n
}

// TODO replace with generic
func newBool(val bool) *bool {
	b := val
	return &b
}

// TODO replace with generic
func newString(val string) *string {
	s := val
	return &s
}

func nilstrEq(source *string, val string) bool {
	if source == nil {
		return val == ""
	}
	return *source == val
}

func nilboolEq(source *bool, val bool) bool {
	if source == nil {
		return val == false
	}
	return *source == val
}

func firstLinkWithRel(links []Link, rel string) *Link {
	for _, link := range links {
		if slices.Contains(link.Rels, rel) {
			return &link
		}
	}
	return nil
}

// Utilities for convenient JSON unmarshalling
// TODO replace a lot of these with generics!

// parseOptTime reads a date, with or without a time (ISO 8601), or nil when it
// is missing or invalid. An RFC 3339 date-time is read as such first: the ISO
// 8601 parser refuses some, e.g. with more than nine digits of fraction.
func parseOptTime(raw any) *time.Time {
	rt, ok := raw.(string)
	if !ok || rt == "" {
		return nil
	}
	if t, ok := parseRFC3339(rt); ok {
		return &t
	}
	return extensions.ParseDate(rt)
}

// parseRFC3339 reads an RFC 3339 date-time with [time.Time.UnmarshalText], and
// also the two forms RFC 3339 allows that it doesn't read: a lowercase "t" or
// "z" (section 5.6), and a leap second, 60 (section 5.7), which a [time.Time]
// can't hold, read as the second before it, so that the date stays the same.
func parseRFC3339(s string) (time.Time, bool) {
	var t time.Time
	if err := t.UnmarshalText([]byte(s)); err == nil {
		return t, true
	}
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[13] != ':' || s[16] != ':' {
		return time.Time{}, false
	}
	b := []byte(s)
	changed := false
	if b[10] == 't' {
		b[10] = 'T'
		changed = true
	}
	if b[len(b)-1] == 'z' {
		b[len(b)-1] = 'Z'
		changed = true
	}
	if b[17] == '6' && b[18] == '0' {
		b[17] = '5'
		b[18] = '9'
		changed = true
	}
	if !changed {
		return time.Time{}, false
	}
	if err := t.UnmarshalText(b); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func parseOptString(raw any) string {
	rs, _ := raw.(string)
	return rs
}

func parseOptBool(raw any) bool {
	rb, _ := raw.(bool)
	return rb
}

func parseOptFloat64(raw any) float64 {
	rb, _ := raw.(float64)
	return rb
}

// parseOptLength reads a length in bytes, a whole number from 0 that an int64
// holds, which may come from JSON (float64) or from in-memory maps built with
// native integer types. Anything else, e.g. a negative number, a fraction or
// a number beyond the range of int64, whose conversion would be
// implementation-specific, is taken as not given.
func parseOptLength(raw any) int64 {
	switch v := raw.(type) {
	case float64:
		// MaxInt64+1 is a power of two, which float64 holds exactly. NaN
		// fails every comparison.
		if v >= 0 && v < math.MaxInt64+1 && v == math.Trunc(v) {
			return int64(v)
		}
	case int64:
		return max(v, 0)
	case int:
		return int64(max(v, 0))
	case uint64:
		if v <= math.MaxInt64 {
			return int64(v)
		}
	}
	return 0
}

// parseOptUint reads a whole number that an int can hold, such as a size in
// bytes or in pixels, which callers take as an int or an int64. Anything
// else, e.g. a fraction or a number beyond the range of int, whose
// conversion would be implementation-specific, is taken as not given.
func parseOptUint(raw any) uint {
	n, _ := parseWholeNumber(raw)
	return n
}

// parseWholeNumber reads a whole number that an int can hold, such as an
// index or a count, and reports whether there is one: see [parseOptUint].
func parseWholeNumber(raw any) (uint, bool) {
	f, ok := raw.(float64)
	// MaxInt+1 is a power of two, which float64 holds exactly. NaN fails
	// every comparison.
	if !ok || !(f >= 0 && f < math.MaxInt+1) || f != math.Trunc(f) {
		return 0, false
	}
	return uint(f), true
}

func float64Positive(f float64) float64 {
	if f < 0 {
		return 0
	}
	return f
}
