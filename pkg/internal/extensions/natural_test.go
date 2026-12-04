package extensions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCompareNaturalAndPaths(t *testing.T) {
	items := []string{
		"10.png",
		"2.png",
		"1.png",
		"11.png",
		"01.png",
		"B.png",
		"a.png",
		"c.png",
	}
	paths := append([]string(nil), items...)
	SortByPath(items, paths)
	assert.Equal(t, []string{
		"01.png",
		"1.png",
		"2.png",
		"10.png",
		"11.png",
		"a.png",
		"B.png",
		"c.png",
	}, items)

	folders := []string{
		"Vol/Ch10/001.png",
		"Vol/Ch2/001.png",
		"Vol/Ch1/001.png",
		"B/2.png",
		"b/1.png",
		"A/2.png",
		"a/1.png",
	}
	fpaths := append([]string(nil), folders...)
	SortByPath(folders, fpaths)
	assert.Equal(t, []string{
		"A/2.png",
		"a/1.png",
		"B/2.png",
		"b/1.png",
		"Vol/Ch1/001.png",
		"Vol/Ch2/001.png",
		"Vol/Ch10/001.png",
	}, folders)

	// Huge digit runs do not overflow int64
	assert.Less(t, CompareNatural("p99999999999999999999999.png", "p100000000000000000000000.png"), 0)

	// Transitivity across invalid UTF-8 and valid strings
	samples := []string{
		"", "a", "A", "0", "00", "2", "10", "a/1", "A/2", "a/10",
		"\x80", "\xff", "\uFFFD", "100%.png", "20%.png",
	}
	for i := range samples {
		assert.Equal(t, 0, ComparePaths(samples[i], samples[i]))
		for j := i + 1; j < len(samples); j++ {
			cij := ComparePaths(samples[i], samples[j])
			cji := ComparePaths(samples[j], samples[i])
			assert.NotEqual(t, 0, cij)
			assert.Equal(t, -cij, cji)
		}
	}
}
