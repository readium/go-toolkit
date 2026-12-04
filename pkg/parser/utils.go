package parser

import (
	"context"
	"strings"

	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
)

func hrefCommonFirstComponent(links manifest.LinkList) string {
	latest := ""
	for _, link := range links {
		u := link.URL(nil, nil)
		if u == nil {
			return ""
		}
		normalized, _, _ := strings.Cut(u.Path(), "/")
		if latest != "" {
			if latest != normalized {
				latest = "" // No distinct prefix
				break
			}
		}
		latest = normalized
	}
	return latest
}

func GuessPublicationTitleFromFileStructure(ctx context.Context, fetcher fetcher.Fetcher) string {
	links, err := fetcher.Links(ctx)
	if err != nil {
		return ""
	}
	return GuessPublicationTitleFromLinks(links)
}

// GuessPublicationTitleFromLinks is [GuessPublicationTitleFromFileStructure]
// for links already listed: the name of the folder holding every link, or ""
// when there is none.
func GuessPublicationTitleFromLinks(links manifest.LinkList) string {
	if len(links) == 0 {
		return ""
	}
	commonFirstComponent := hrefCommonFirstComponent(links)
	if commonFirstComponent == "" {
		return ""
	}
	// A single file at the root is no folder. The component is decoded, so it is
	// compared with the decoded path: a file named "a b.png" has the href "a%20b.png".
	if u := links[0].URL(nil, nil); u == nil || commonFirstComponent == u.Path() {
		return ""
	}

	return commonFirstComponent
}
