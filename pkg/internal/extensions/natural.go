package extensions

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func nextNaturalRuneKey(s string) (key rune, size int) {
	r, n := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && n == 1 {
		return 0x110000 + rune(s[0]), 1
	}
	return unicode.ToLower(r), n
}

func consumeDigits(s string) (trimmed string, consumed int) {
	i := 0
	for i < len(s) && isASCIIDigit(s[i]) {
		i++
	}
	run := s[:i]
	j := 0
	for j < len(run) && run[j] == '0' {
		j++
	}
	return run[j:], i
}

// CompareNatural compares two names the way people expect them to be ordered:
// runs of ASCII digits compare as the numbers they spell ("2" before "10"),
// and letters regardless of their case. Names which only differ in case or in
// leading zeros compare equal, see [ComparePaths] for a total order.
func CompareNatural(a, b string) int {
	for len(a) > 0 && len(b) > 0 {
		da := isASCIIDigit(a[0])
		db := isASCIIDigit(b[0])
		if da && db {
			na, ca := consumeDigits(a)
			nb, cb := consumeDigits(b)
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			a = a[ca:]
			b = b[cb:]
			continue
		}
		if da != db {
			if da {
				kb, _ := nextNaturalRuneKey(b)
				if '0' < kb {
					return -1
				}
				return 1
			}
			ka, _ := nextNaturalRuneKey(a)
			if ka < '0' {
				return -1
			}
			return 1
		}
		ka, sa := nextNaturalRuneKey(a)
		kb, sb := nextNaturalRuneKey(b)
		if ka != kb {
			if ka < kb {
				return -1
			}
			return 1
		}
		a = a[sa:]
		b = b[sb:]
	}
	switch {
	case len(a) < len(b):
		return -1
	case len(a) > len(b):
		return 1
	default:
		return 0
	}
}

// ComparePaths orders slash-separated paths folder by folder with
// [CompareNatural], so that the files of a folder stay together and "Ch2/"
// comes before "Ch10/". Segments which compare equal that way are ordered by
// their bytes, so that only identical paths compare equal.
func ComparePaths(a, b string) int {
	ra, rb := a, b
	for {
		sa, nextA, moreA := strings.Cut(ra, "/")
		sb, nextB, moreB := strings.Cut(rb, "/")
		if c := CompareNatural(sa, sb); c != 0 {
			return c
		}
		if c := strings.Compare(sa, sb); c != 0 {
			return c
		}
		if moreA != moreB {
			if !moreA {
				return -1
			}
			return 1
		}
		if !moreA {
			return 0
		}
		ra, rb = nextA, nextB
	}
}

type pathSorter[T any] struct {
	items []T
	paths []string
}

func (s *pathSorter[T]) Len() int { return len(s.items) }

func (s *pathSorter[T]) Less(i, j int) bool {
	return ComparePaths(s.paths[i], s.paths[j]) < 0
}

func (s *pathSorter[T]) Swap(i, j int) {
	s.items[i], s.items[j] = s.items[j], s.items[i]
	s.paths[i], s.paths[j] = s.paths[j], s.paths[i]
}

// SortByPath sorts items stably by their decoded paths with [ComparePaths],
// paths[i] being the path of items[i]. The paths are swapped with the items.
func SortByPath[T any](items []T, paths []string) {
	if len(items) <= 1 {
		return
	}
	sort.Stable(&pathSorter[T]{items: items, paths: paths})
}
