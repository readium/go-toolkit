package audio

import (
	"bytes"
	"context"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"path"
	"strings"

	"github.com/dhowden/tag"
	"github.com/readium/go-toolkit/pkg/fetcher"
	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/pub"
	"golang.org/x/image/bmp"
	"golang.org/x/image/webp"
)

// coverHref is the synthetic HREF under which an extracted cover image is served.
const coverHref = pub.ServiceHrefPrefix + "cover"

// coverServiceFactory builds a [pub.ServiceFactory] serving the cover image
// embedded in an audio file's tags. It returns nil when there is no usable
// cover.
func coverServiceFactory(ctx context.Context, pic *tag.Picture) pub.ServiceFactory {
	if pic == nil || len(pic.Data) == 0 || len(pic.Data) > maxTagBytes {
		return nil
	}

	var cfg image.Config
	var ext string
	var mt *mediatype.MediaType
	var err error
	r := bytes.NewReader(pic.Data)
	switch http.DetectContentType(pic.Data) {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(r)
		mt, ext = &mediatype.JPEG, "jpg"
	case "image/png":
		cfg, err = png.DecodeConfig(r)
		mt, ext = &mediatype.PNG, "png"
	case "image/gif":
		cfg, err = gif.DecodeConfig(r)
		mt, ext = &mediatype.GIF, "gif"
	case "image/webp":
		cfg, err = webp.DecodeConfig(r)
		mt, ext = &mediatype.WEBP, "webp"
	case "image/bmp":
		cfg, err = bmp.DecodeConfig(r)
		mt, ext = &mediatype.BMP, "bmp"
	default:
		if len(pic.Data) < 16 || string(pic.Data[4:8]) != "ftyp" {
			return nil
		}
		cfg = avifCoverConfig(ctx, pic.Data)
		mt, ext = &mediatype.AVIF, "avif"
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil
	}
	link := manifest.Link{
		Href:      manifest.MustNewHREFFromString(coverHref+"."+ext, false),
		MediaType: mt,
		Rels:      manifest.Strings{"cover"},
		Width:     uint(cfg.Width),
		Height:    uint(cfg.Height),
	}

	// Clone so a small cover extracted from a larger tag block doesn't keep the
	// whole tag buffer alive on the publication.
	data := bytes.Clone(pic.Data)
	return func(_ pub.Context, _ bool) pub.Service {
		return coverService{link: link, data: data}
	}
}

// coverService exposes an in-memory cover image as a publication resource.
type coverService struct {
	link manifest.Link
	data []byte
}

func (s coverService) Links() manifest.LinkList {
	return manifest.LinkList{s.link}
}

func (s coverService) Get(_ context.Context, link manifest.Link) (fetcher.Resource, bool) {
	u, cover := link.URL(nil, nil), s.link.URL(nil, nil)
	if u == nil || !strings.Contains(u.Path(), path.Base(cover.Path())) || !u.Equivalent(cover) {
		return nil, false
	}
	data := s.data
	return fetcher.NewBytesResource(s.link, func() []byte { return data }), true
}

func (s coverService) Close() {}
