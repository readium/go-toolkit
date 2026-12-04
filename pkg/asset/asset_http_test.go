package asset

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/readium/go-toolkit/pkg/archive"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newRangeTestClient(data []byte, contentType string) *http.Client {
	return &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			h := make(http.Header)
			h.Set("Accept-Ranges", "bytes")
			h.Set("Content-Type", contentType)
			if req.Method == http.MethodHead {
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        h,
					ContentLength: int64(len(data)),
					Body:          io.NopCloser(bytes.NewReader(nil)),
					Request:       req,
				}, nil
			}
			rng := req.Header.Get("Range")
			if rng == "" {
				return &http.Response{
					StatusCode:    http.StatusOK,
					Header:        h,
					ContentLength: int64(len(data)),
					Body:          io.NopCloser(bytes.NewReader(data)),
					Request:       req,
				}, nil
			}
			parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
			start, _ := strconv.ParseInt(parts[0], 10, 64)
			end, _ := strconv.ParseInt(parts[1], 10, 64)
			if end >= int64(len(data)) {
				end = int64(len(data)) - 1
			}
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			slice := data[start : end+1]
			return &http.Response{
				StatusCode:    http.StatusPartialContent,
				Header:        h,
				ContentLength: int64(len(slice)),
				Body:          io.NopCloser(bytes.NewReader(slice)),
				Request:       req,
			}, nil
		}),
	}
}

func TestHTTPAssetSniffsManifestWithoutHEADOrRangesAndGenericZIP(t *testing.T) {
	// 1. Remote Divina manifest where HEAD returns 405, Content-Type is application/json, and no Accept-Ranges (#9 HTTP)
	divinaJSON := []byte(`{"metadata":{"title":"Remote Comic"},"readingOrder":[{"href":"p1.png","type":"image/png"}]}`)
	var manifestGets int
	manifestClient := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodHead {
				return &http.Response{
					StatusCode: http.StatusMethodNotAllowed,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Request:    req,
				}, nil
			}
			manifestGets++
			h := make(http.Header)
			h.Set("Content-Type", "application/json")
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        h,
				ContentLength: -1,
				Body:          io.NopCloser(bytes.NewReader(divinaJSON)),
				Request:       req,
			}, nil
		}),
	}
	mu, err := url.AbsoluteURLFromString("http://example.test/download?id=1")
	require.NoError(t, err)
	ma := HTTP(manifestClient, mu)
	assert.Equal(t, mediatype.ReadiumDivinaManifest, ma.MediaType(t.Context()))

	mf, err := ma.CreateFetcher(t.Context(), Dependencies{}, "")
	require.NoError(t, err)
	links, err := mf.Links(t.Context())
	require.NoError(t, err)
	res := mf.Get(t.Context(), links[0])
	got, rerr := res.Read(t.Context(), 0, 0)
	res.Close()
	require.Nil(t, rerr)
	assert.Equal(t, divinaJSON, got)
	assert.Equal(t, 1, manifestGets, "manifest read during probe should be reused once")

	// 2. Generic application/octet-stream CBZ at extensionless URL refines to CBZ on CreateFetcher (#9 HTTP)
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, err := zw.Create("001.png")
	require.NoError(t, err)
	_, err = w.Write([]byte("png"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	cbzData := zbuf.Bytes()

	zipClient := newRangeTestClient(cbzData, "application/octet-stream")
	zu, err := url.AbsoluteURLFromString("http://example.test/download-cbz")
	require.NoError(t, err)
	za := HTTP(zipClient, zu)
	zf, err := za.CreateFetcher(t.Context(), Dependencies{
		ArchiveFactory: archive.NewHTTPArchiveFactory(zipClient, archive.RemoteArchiveConfig{}),
	}, "")
	require.NoError(t, err)
	defer zf.Close()
	assert.Equal(t, mediatype.CBZ, za.MediaType(t.Context()))
}

func TestHTTPAssetSniffsEPUBWhenMimetypeIsNotFirstEntry(t *testing.T) {
	// Build an EPUB > 64 KiB where mimetype is the LAST entry and compressed with Deflate,
	// so the initial 64 KiB sniff window contains neither mimetype nor the central directory.
	var epubBuf bytes.Buffer
	zw := zip.NewWriter(&epubBuf)

	filler := make([]byte, 80<<10)
	_, err := rand.Read(filler)
	require.NoError(t, err)
	fw, err := zw.CreateHeader(&zip.FileHeader{Name: "OEBPS/images/cover.bin", Method: zip.Store})
	require.NoError(t, err)
	_, err = fw.Write(filler)
	require.NoError(t, err)

	cw, err := zw.Create("META-INF/container.xml")
	require.NoError(t, err)
	_, err = cw.Write([]byte(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`))
	require.NoError(t, err)

	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Deflate})
	require.NoError(t, err)
	_, err = mw.Write([]byte("application/epub+zip"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	epubData := epubBuf.Bytes()
	require.Greater(t, len(epubData), httpSniffLength)

	client := newRangeTestClient(epubData, "application/octet-stream")
	eu, err := url.AbsoluteURLFromString("http://example.test/download-epub")
	require.NoError(t, err)
	ea := HTTP(client, eu)

	ef, err := ea.CreateFetcher(t.Context(), Dependencies{
		ArchiveFactory: archive.NewHTTPArchiveFactory(client, archive.RemoteArchiveConfig{}),
	}, "")
	require.NoError(t, err)
	defer ef.Close()
	assert.Equal(t, mediatype.EPUB, ea.MediaType(t.Context()))
}
