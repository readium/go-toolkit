package fetcher

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/readium/go-toolkit/pkg/manifest"
	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The HTTP fetcher resolves HREFs against its base URL, but a `..` or root-absolute
// HREF must not let a request reach a path outside the base, matching the containment
// of the file and object-store fetchers.
func TestHTTPFetcherContainsPath(t *testing.T) {
	base, err := url.AbsoluteURLFromString("http://example.com/pub/")
	require.NoError(t, err)
	f := NewHTTPFetcher("", http.DefaultClient, base)

	// Escaping HREFs do not resolve to a network resource.
	for _, href := range []string{"../secret.txt", "../../secret.txt", "/secret.txt", "audio/../../secret.txt"} {
		res := f.Get(t.Context(), manifest.Link{Href: manifest.MustNewHREFFromString(href, false)})
		_, ok := res.(*httpResource)
		assert.Falsef(t, ok, "escaping href %q should not resolve", href)
	}

	// HREFs within the base resolve to the expected absolute URL.
	for _, tt := range []struct{ href, url string }{
		{"audio/track.mp3", "http://example.com/pub/audio/track.mp3"},
		{"audio/../cover.jpg", "http://example.com/pub/cover.jpg"},
	} {
		res := f.Get(t.Context(), manifest.Link{Href: manifest.MustNewHREFFromString(tt.href, false)})
		hres, ok := res.(*httpResource)
		require.Truef(t, ok, "href %q should resolve", tt.href)
		assert.Equal(t, tt.url, hres.url.String())
	}
}

// The bare-file remote resources advertise efficient streaming; archive
// entries advertise it based on their compression method. (S3 and GCS: in
// fetcher_cloud_test.go.)
var (
	_ EfficientStreamer = (*httpResource)(nil)
	_ EfficientStreamer = (*entryResource)(nil)
)

// Stream must perform exactly one upstream request per call: an un-ranged GET
// (answered with 200) when streaming the whole resource, and a single ranged
// GET (answered with 206) when streaming a range.
func TestHTTPResourceStream(t *testing.T) {
	payload := make([]byte, 100_000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	u, err := url.AbsoluteURLFromString(srv.URL + "/file.bin")
	require.NoError(t, err)
	res := NewHTTPResource(manifest.Link{}, srv.Client(), u)

	// Whole resource: no Range header is sent, and the origin's 200 response
	// must be accepted.
	var buf bytes.Buffer
	n, rerr := res.Stream(t.Context(), &buf, 0, 0)
	require.Nil(t, rerr)
	assert.Equal(t, int64(len(payload)), n)
	assert.Equal(t, payload, buf.Bytes())
	mu.Lock()
	assert.Equal(t, []string{""}, ranges)
	ranges = nil
	mu.Unlock()

	// Ranged: a single ranged request, answered with 206.
	buf.Reset()
	n, rerr = res.Stream(t.Context(), &buf, 100, 199)
	require.Nil(t, rerr)
	assert.Equal(t, int64(100), n)
	assert.Equal(t, payload[100:200], buf.Bytes())
	mu.Lock()
	assert.Equal(t, []string{"bytes=100-199"}, ranges)
	mu.Unlock()
}

// Resources created by the same HTTPFetcher share learned sizes, so serving
// many requests for the same file — each of which needs Length for the
// Content-Length header — performs a single HEAD request in total.
func TestHTTPFetcherSharesResourceSize(t *testing.T) {
	payload := make([]byte, 1234)

	var mu sync.Mutex
	heads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			mu.Lock()
			heads++
			mu.Unlock()
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	base, err := url.AbsoluteURLFromString(srv.URL + "/")
	require.NoError(t, err)
	f := NewHTTPFetcher("", srv.Client(), base)
	link := manifest.Link{Href: manifest.MustNewHREFFromString("file.bin", false)}

	for range 3 {
		res := f.Get(t.Context(), link)
		n, rerr := res.Length(t.Context())
		require.Nil(t, rerr)
		assert.Equal(t, int64(1234), n)
		res.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, heads, "size should be learned once and shared across resources")
}

func TestHTTPRangeValidation(t *testing.T) {
	for _, tc := range []struct {
		name, header, body string
		ok                 bool
	}{
		{"exact", "bytes 2-5/8", "abcd", true},
		{"clamped", "bytes 2-3/4", "ab", true},
		{"wrong offset", "bytes 1-4/8", "abcd", false},
		{"short range", "bytes 2-3/8", "ab", false},
		{"short body", "bytes 2-5/8", "abc", false},
		{"extra byte", "bytes 2-5/8", "abcde", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", tc.header)
				w.WriteHeader(http.StatusPartialContent)
				w.(http.Flusher).Flush()
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			u, err := url.AbsoluteURLFromString(srv.URL)
			require.NoError(t, err)
			res := NewHTTPResource(manifest.Link{}, srv.Client(), u)
			data, rerr := res.Read(t.Context(), 2, 5)
			if tc.ok {
				require.Nil(t, rerr)
				assert.Equal(t, tc.body, string(data))
			} else {
				require.NotNil(t, rerr)
				assert.Empty(t, data)
				var out bytes.Buffer
				_, rerr := res.Stream(t.Context(), &out, 2, 5)
				require.NotNil(t, rerr)
				assert.LessOrEqual(t, out.Len(), 4)
			}
		})
	}
}

func TestHTTPPinThroughTransformation(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("/first", http.RedirectHandler("/second", http.StatusFound))
	mux.HandleFunc("/second", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "chapter", time.Time{}, bytes.NewReader([]byte("chapter")))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	u, err := url.AbsoluteURLFromString(srv.URL + "/first")
	require.NoError(t, err)
	res := NewHTTPResource(manifest.Link{}, srv.Client(), u)
	_, rerr := res.Length(t.Context())
	require.Nil(t, rerr)
	cached := NewTransformingResource(res, true, func(data []byte) []byte { return data })
	data, rerr := cached.Read(t.Context(), 0, 0)
	require.Nil(t, rerr)
	require.Equal(t, "chapter", string(data))
	pinned, err := PinLocation(cached)
	require.NoError(t, err)
	assert.Equal(t, u.String(), pinned.String())
	_, rerr = cached.Read(t.Context(), 0, 0)
	require.NotNil(t, rerr)
	pinned, err = PinLocation(ProxyResource{Res: res})
	require.NoError(t, err)
	assert.Equal(t, u.String(), pinned.String())
	// Each URL exposed to the caller has its own backing net/url.URL.
	u.Raw().Path = "/second"
	pinned.Raw().Path = "/second"
	res.(Located).Location().Raw().Path = "/second"
	_, rerr = res.Length(t.Context())
	require.NotNil(t, rerr)
	var out bytes.Buffer
	_, rerr = res.Stream(t.Context(), &out, 0, 0)
	require.NotNil(t, rerr)
	assert.Empty(t, out.Bytes())
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPFetcherAwkwardNames(t *testing.T) {
	client := &http.Client{
		Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader([]byte("ok-body"))),
				Request:    req,
			}, nil
		}),
	}
	for _, tc := range []struct {
		rawURL string
		href   string
	}{
		{"http://example.test/100%25.json", "100%.json"},
		{"http://example.test/page%20one.txt", "page one.txt"},
		{"http://example.test/page%20one.txt", "page%20one.txt"},
		{"http://example.test/c:file.txt", "c:file.txt"},
	} {
		u, err := url.AbsoluteURLFromString(tc.rawURL)
		require.NoError(t, err)
		var hf *HTTPFetcher
		require.NotPanics(t, func() {
			hf = NewHTTPFetcher(tc.href, client, u)
		})
		links, err := hf.Links(t.Context())
		require.NoError(t, err, tc.rawURL)
		require.Len(t, links, 1)

		res := hf.Get(t.Context(), links[0])
		data, rerr := res.Read(t.Context(), 0, 0)
		res.Close()
		require.Nil(t, rerr, tc.rawURL)
		assert.Equal(t, []byte("ok-body"), data)
	}
}
