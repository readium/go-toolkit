package pdf

import (
	"context"
	"slices"
	"strconv"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
)

// MaxPageCount bounds the pages the positions service of a PDF counts,
// whatever number of pages the manifest declares (or the page tree of the PDF,
// when it can't be checked): a position is held in memory for each page,
// about 240 bytes, so that 100,000 pages take about 24 MB, below the toolkit's
// other limits on what it reads into memory (32 MiB), for more pages than all
// but exceptional PDFs have.
const MaxPageCount = 100_000

// Positions Service for a PDF.
type PositionsService struct {
	public          bool
	fetcher         fetcher.Fetcher
	link            manifest.Link
	pageCount       uint
	tableOfContents manifest.LinkList
	positions       [][]manifest.Locator
	computed        bool
}

func (s *PositionsService) Close() {}

func (s *PositionsService) Links() manifest.LinkList {
	if !s.public {
		return nil
	}
	return manifest.LinkList{pub.PositionsLink}
}

func (s *PositionsService) Get(ctx context.Context, link manifest.Link) (fetcher.Resource, bool) {
	if !s.public {
		return nil, false
	}
	return pub.GetForPositionsService(ctx, s, link)
}

// Positions implements pub.PositionsService
func (s *PositionsService) Positions(ctx context.Context) []manifest.Locator {
	poss := s.PositionsByReadingOrder(ctx)
	if len(poss) == 0 {
		return []manifest.Locator{}
	}
	return slices.Clone(poss[0])
}

// PositionsByReadingOrder implements PositionsService
func (s *PositionsService) PositionsByReadingOrder(ctx context.Context) [][]manifest.Locator {
	if !s.computed {
		s.positions = s.computePositions(ctx)
		s.computed = true
	}
	return s.positions
}

func (s *PositionsService) computePositions(ctx context.Context) [][]manifest.Locator {
	count := min(s.pageCount, MaxPageCount)
	if count == 0 {
		return [][]manifest.Locator{}
	}

	if s.fetcher != nil {
		res := s.fetcher.Get(ctx, s.link)
		length, rerr := res.Length(ctx)
		res.Close()
		if rerr == nil && length >= 0 && uint64(length) < uint64(count) {
			count = uint(length)
		}
	}
	if count == 0 {
		return [][]manifest.Locator{}
	}

	u := s.link.URL(nil, nil)
	basePrefix := ""
	if u != nil {
		basePrefix = u.Normalize().String() + "#"
	}

	var tocTitles map[string]string
	if len(s.tableOfContents) > 0 {
		tocTitles = make(map[string]string, len(s.tableOfContents))
		for i := range s.tableOfContents {
			l := &s.tableOfContents[i]
			if lu := l.URL(nil, nil); lu != nil {
				key := lu.Normalize().String()
				if _, exists := tocTitles[key]; !exists {
					tocTitles[key] = l.Title
				}
			}
		}
	}

	typ := s.link.MediaType
	if typ == nil {
		typ = &mediatype.PDF
	}

	locators := make([]manifest.Locator, count)
	progressions := make([]float64, count)
	pageNums := make([]uint, count)
	fragments := make([][]string, count)

	for i := uint(0); i < count; i++ {
		progressions[i] = float64(i) / float64(count)
		pageNums[i] = i + 1
		frag := "page=" + strconv.FormatUint(uint64(i+1), 10)
		fragments[i] = []string{frag}

		var title string
		if tocTitles != nil && basePrefix != "" {
			title = tocTitles[basePrefix+frag]
		}

		locators[i] = manifest.Locator{
			Href:      u,
			MediaType: *typ,
			Locations: manifest.Locations{
				Fragments:        fragments[i],
				Progression:      &progressions[i],
				TotalProgression: &progressions[i],
				Position:         &pageNums[i],
			},
			Title: title,
		}
	}
	return [][]manifest.Locator{locators}
}

func PositionsServiceFactory() pub.ServiceFactory {
	return func(context pub.Context, public bool) pub.Service {
		if len(context.Manifest.ReadingOrder) == 0 {
			return nil
		}

		var count uint
		if context.Manifest.Metadata.NumberOfPages != nil {
			count = *context.Manifest.Metadata.NumberOfPages
		}

		return &PositionsService{
			public:          public,
			fetcher:         context.Fetcher,
			link:            context.Manifest.ReadingOrder[0],
			pageCount:       count,
			tableOfContents: context.Manifest.TableOfContents,
		}
	}
}
