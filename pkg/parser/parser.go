package parser

import (
	"context"
	"errors"

	"github.com/readium/go-toolkit/pkg/asset"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/pub"
)

// ErrNoParser is the error the streamer returns when none of its parsers
// recognizes an asset as a publication. Test for it with [errors.Is].
var ErrNoParser = errors.New("cannot find a parser for this asset")

type PublicationParser interface {
	Parse(ctx context.Context, asset asset.PublicationAsset, f fetcher.Fetcher) (*pub.Builder, error)
}
