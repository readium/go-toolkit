package url

import (
	"errors"
	"fmt"
	gurl "net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"golang.org/x/net/idna"
)

// A Uniform Resource Locator.
//
// https://url.spec.whatwg.org/
type URL interface {
	Path() string            // Decoded path segments identifying a location.
	Filename() string        // Decoded filename portion of the URL path.
	Extension() string       // Extension of the filename portion of the URL path.
	RemoveQuery() URL        // Returns a copy of this URL after dropping its query.
	Fragment() string        // Returns the decoded fragment present in this URL, if any.
	RemoveFragment() URL     // Returns a copy of this URL after dropping its fragment.
	Resolve(url URL) URL     // Resolves the given [url] to this URL.
	Relativize(url URL) URL  // Relativizes the given [url] against this URL.
	Normalize() URL          // Normalizes the URL using a subset of the RFC-3986 rules (https://datatracker.ietf.org/doc/html/rfc3986#section-6).
	String() string          // Encodes the URL to a string.
	Raw() *gurl.URL          // Returns the underlying Go URL.
	Equivalent(url URL) bool // Returns whether the receiver is equivalent to the given `url` after normalization.
}

// IsRemoteReference reports whether a URL has a scheme or names an
// authority. Both kinds of reference point outside a publication container.
func IsRemoteReference(u URL) bool {
	if u == nil {
		return false
	}
	raw := u.Raw()
	return raw.IsAbs() || raw.Host != "" || raw.User != nil || strings.HasPrefix(u.String(), "//")
}

// Creates a [RelativeURL] from a percent-decoded path.
//
// It is meant for hrefs written without percent-encoding: "?" and "#" still
// start a query and a fragment. Use [URLFromPath] for the names of files,
// which may hold them.
func URLFromDecodedPath(path string) (RelativeURL, error) {
	return RelativeURLFromString(extensions.AddPercentEncodingPath(path))
}

// URLFromPath creates a [RelativeURL] whose decoded path is exactly the given
// one, such as the name of a file or archive entry. Every character which
// can't appear as is in a URL path is percent-encoded, "%", "?" and "#"
// included, rather than taken for the start of an escape, a query or a
// fragment, and a colon in the first segment doesn't make it a scheme. A path
// starting with "//" is an error: it would be taken for a host.
func URLFromPath(path string) (RelativeURL, error) {
	if strings.HasPrefix(path, "//") {
		return RelativeURL{}, fmt.Errorf("path %q starts with //, which would be taken for a host", path)
	}
	return RelativeURLFromGo(&gurl.URL{Path: path})
}

// A proxy for [URLFromString] that panics on error.
func MustURLFromString(url string) URL {
	u, err := URLFromString(url)
	if err != nil {
		panic(err)
	}
	return u
}

// Creates a [URL] from its encoded string representation.
func URLFromString(url string) (URL, error) {
	u, err := gurl.Parse(url)
	if err != nil {
		return nil, err
	}
	return URLFromGo(u)
}

// Create a [URL] from a Go net/url URL.
func URLFromGo(url *gurl.URL) (URL, error) {
	if url.IsAbs() {
		return AbsoluteURLFromGo(url)
	} else {
		return RelativeURLFromGo(url)
	}
}

// Represents a relative Uniform Resource Locator.
// RelativeURL implements URL
type RelativeURL struct {
	url        *gurl.URL
	normalized bool
}

func (u RelativeURL) Path() string {
	return u.url.Path
}

// Filename implements URL
func (u RelativeURL) Filename() string {
	if strings.HasSuffix(u.url.Path, "/") {
		return ""
	}
	return path.Base(u.url.Path)
}

// Extension implements URL
func (u RelativeURL) Extension() string {
	return strings.TrimPrefix(path.Ext(u.Filename()), ".")
}

// RemoveQuery implements URL
func (u RelativeURL) RemoveQuery() URL {
	res := *u.url
	res.ForceQuery = false
	res.RawQuery = ""
	return RelativeURL{url: &res, normalized: u.normalized}
}

// Fragment implements URL
func (u RelativeURL) Fragment() string {
	return u.url.Fragment
}

// RemoveFragment implements URL
func (u RelativeURL) RemoveFragment() URL {
	res := *u.url
	res.Fragment = ""
	res.RawFragment = ""
	return RelativeURL{url: &res, normalized: u.normalized}
}

// Resolve implements URL
func (u RelativeURL) Resolve(url URL) URL {
	if _, ok := url.(AbsoluteURL); ok {
		return url
	} else if rel, ok := url.(RelativeURL); ok {
		res := u.url.ResolveReference(rel.url)

		// ResolveReference always adds a fowards slash to the path, even if the given URL has no slash prefix.
		// To match the other toolkits, we remove the slash if the URL and the given URL have no slash.
		if strings.HasPrefix(res.Path, "/") {
			if len(rel.url.Path) == 0 {
				res.Path = res.Path[1:]
			} else if !strings.HasPrefix(rel.url.Path, "/") && !strings.HasPrefix(u.url.Path, "/") {
				res.Path = res.Path[1:]
			}
		}

		return RelativeURL{url: res}
	} else {
		panic("URL type not supported")
	}
}

// Relativize implements URL
// Note that unlike other functions, this can return nil!
// Logic copied from Java: https://github.com/openjdk/jdk/blob/de90204b60c408ef258a2d2515ad252de4b23536/src/java.base/share/classes/java/net/URI.java#L2269
func (u RelativeURL) Relativize(url URL) URL {
	if url, ok := url.(RelativeURL); ok {
		if len(u.url.Opaque) > 0 || len(url.url.Opaque) > 0 {
			return url
		}
		if u.url.Scheme != url.url.Scheme || u.url.Host != url.url.Host {
			return url
		}

		bp := path.Clean(u.url.Path)
		cp := path.Clean(url.url.Path)
		if bp != cp {
			if !strings.HasSuffix(bp, "/") {
				bp = bp + "/"
			}
			if !strings.HasPrefix(cp, bp) {
				return url
			}
		}

		return RelativeURL{url: &gurl.URL{
			Path:       cp[len(bp):],
			Fragment:   url.url.Fragment,
			RawQuery:   url.url.RawQuery,
			ForceQuery: url.url.ForceQuery,
		}}
	}

	// Cannot relativize a relative URL against an non-relative URL.
	return url
}

const upperhex = "0123456789ABCDEF"

func unhex(c byte) (byte, bool) {
	switch {
	case '0' <= c && c <= '9':
		return c - '0', true
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10, true
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// normalizePathEscapes decodes unreserved characters and uppercases other
// escapes. Reserved characters keep their meaning as encoded path data.
func normalizePathEscapes(raw string) string {
	if !strings.Contains(raw, "%") {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '%' || i+2 >= len(raw) {
			out.WriteByte(raw[i])
			continue
		}
		hi, okHi := unhex(raw[i+1])
		lo, okLo := unhex(raw[i+2])
		if c := hi<<4 | lo; !okHi || !okLo {
			out.WriteString(raw[i : i+3])
		} else if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			out.WriteByte(c)
		} else {
			out.WriteByte('%')
			out.WriteByte(upperhex[hi])
			out.WriteByte(upperhex[lo])
		}
		i += 2
	}
	return out.String()
}

// Normalize implements URL
func (u RelativeURL) Normalize() URL {
	if u.normalized {
		// Already normalized
		return u
	}

	res := *u.url
	var hadSlash bool
	if strings.HasSuffix(res.Path, "/") {
		hadSlash = true
	}
	res.Path = path.Clean(res.Path)
	res.RawPath = normalizePathEscapes(res.RawPath)
	if hadSlash && res.Path != "/" {
		res.Path += "/"
	}

	return RelativeURL{url: &res, normalized: true}
}

// String implements URL
func (u RelativeURL) String() string {
	return u.url.String()
}

// Raw implements URL
func (u RelativeURL) Raw() *gurl.URL {
	return u.url
}

// Equivalent implements URL
func (u RelativeURL) Equivalent(url URL) bool {
	return u.Normalize().String() == url.Normalize().String()
}

// Creates a [RelativeURL] from its encoded string representation.
func RelativeURLFromString(url string) (RelativeURL, error) {
	u, err := gurl.Parse(url)
	if err != nil {
		return RelativeURL{}, err
	}
	return RelativeURLFromGo(u)
}

// Create a [RelativeURL] from a Go net/url URL.
func RelativeURLFromGo(url *gurl.URL) (RelativeURL, error) {
	if url.IsAbs() {
		return RelativeURL{}, errors.New("URL is not relative")
	}
	return RelativeURL{url: url}, nil
}

type AbsoluteURL struct {
	url        *gurl.URL
	scheme     Scheme
	normalized bool
}

// Clone returns a copy whose underlying net/url.URL can be modified independently.
func (u AbsoluteURL) Clone() AbsoluteURL {
	if u.url != nil {
		raw := *u.url
		u.url = &raw
	}
	return u
}

// Path implements URL
func (u AbsoluteURL) Path() string {
	return u.url.Path
}

// Filename implements URL
func (u AbsoluteURL) Filename() string {
	if strings.HasSuffix(u.url.Path, "/") {
		return ""
	}
	return path.Base(u.url.Path)
}

// Extension implements URL
func (u AbsoluteURL) Extension() string {
	return strings.TrimPrefix(path.Ext(u.Filename()), ".")
}

// RemoveQuery implements URL
func (u AbsoluteURL) RemoveQuery() URL {
	res := *u.url
	res.ForceQuery = false
	res.RawQuery = ""
	return AbsoluteURL{url: &res, scheme: u.scheme, normalized: u.normalized}
}

// Fragment implements URL
func (u AbsoluteURL) Fragment() string {
	return u.url.Fragment
}

// RemoveFragment implements URL
func (u AbsoluteURL) RemoveFragment() URL {
	res := *u.url
	res.Fragment = ""
	res.RawFragment = ""
	return AbsoluteURL{url: &res, scheme: u.scheme, normalized: u.normalized}
}

// Resolve implements URL
func (u AbsoluteURL) Resolve(url URL) URL {
	if _, ok := url.(AbsoluteURL); ok {
		return url
	} else if rel, ok := url.(RelativeURL); ok {
		res := u.url.ResolveReference(rel.url)
		return AbsoluteURL{url: res, scheme: u.scheme}
	} else {
		panic("URL type not supported")
	}
}

// Relativize implements URL
// Note that unlike other functions, this can return nil!
// Logic copied from Java: https://github.com/openjdk/jdk/blob/de90204b60c408ef258a2d2515ad252de4b23536/src/java.base/share/classes/java/net/URI.java#L2269
func (u AbsoluteURL) Relativize(url URL) URL {
	if url, ok := url.(AbsoluteURL); ok {
		if len(u.url.Opaque) > 0 || len(url.url.Opaque) > 0 {
			return url
		}
		if u.url.Scheme != url.url.Scheme || u.url.Host != url.url.Host {
			return url
		}

		bp := path.Clean(u.url.Path)
		cp := path.Clean(url.url.Path)
		if bp != cp {
			if !strings.HasSuffix(bp, "/") {
				bp = bp + "/"
			}
			if !strings.HasPrefix(cp, bp) {
				return url
			}
		}

		return RelativeURL{url: &gurl.URL{
			Path:       cp[len(bp):],
			Fragment:   url.url.Fragment,
			RawQuery:   url.url.RawQuery,
			ForceQuery: url.url.ForceQuery,
		}}
	}

	// Cannot relativize an absolute URL against a relative URL.
	return url
}

// Normalize implements URL
func (u AbsoluteURL) Normalize() URL {
	if u.normalized {
		// Already normalized
		return u
	}

	res := *u.url
	var hadSlash bool
	if strings.HasSuffix(res.Path, "/") {
		hadSlash = true
	}
	res.Path = path.Clean(res.Path)
	res.RawPath = normalizePathEscapes(res.RawPath)
	if hadSlash && res.Path != "/" {
		res.Path += "/"
	}

	res.Scheme = SchemeFromString(res.Scheme).String()
	// The host name alone is put through IDNA, or its port would be encoded
	// in its last label, and an IP literal is left as it is. Its case is
	// lowered first: a host name is compared regardless of case (RFC 3986,
	// section 6.2.2.1), and Punycode, which maps nothing, writes a capital
	// letter as a character of its own.
	if host := res.Hostname(); mayBeDNSName(host) && !strings.HasPrefix(res.Host, "[") {
		lower := lowerHost(host)
		asciiHost, err := idna.ToASCII(lower)
		if err != nil {
			asciiHost = lower
		}
		if asciiHost != host {
			// The port, or a colon without one, is kept as it is.
			res.Host = asciiHost + res.Host[len(host):]
		}
	}

	return AbsoluteURL{url: &res, scheme: Scheme(res.Scheme), normalized: true}
}

func mayBeDNSName(host string) bool {
	if len(host) == 0 || len(host) > extensions.MaxHostLength {
		return false
	}
	for rest := host; ; {
		label, after, more := strings.Cut(rest, ".")
		if len(label) > extensions.MaxLabelLength && utf8.RuneCountInString(label) > extensions.MaxLabelLength {
			return false
		}
		if !more {
			return true
		}
		rest = after
	}
}

func lowerHost(host string) string {
	if !utf8.ValidString(host) {
		return host
	}
	var out strings.Builder
	changed := false
	for i, r := range host {
		lr := r
		// Leave U+0130 (Latin Capital Letter I With Dot Above) untouched so it
		// doesn't collapse onto ASCII 'i'.
		if r != '\u0130' {
			lr = unicode.ToLower(r)
		}
		if lr != r && !changed {
			changed = true
			out.Grow(len(host))
			out.WriteString(host[:i])
		}
		if changed {
			out.WriteRune(lr)
		}
	}
	if !changed {
		return host
	}
	return out.String()
}

// String implements URL
func (u AbsoluteURL) String() string {
	return u.url.String()
}

// Raw implements URL
func (u AbsoluteURL) Raw() *gurl.URL {
	return u.url
}

// Equivalent implements URL
func (u AbsoluteURL) Equivalent(url URL) bool {
	return u.Normalize().String() == url.Normalize().String()
}

// Identifies the type of URL.
func (u AbsoluteURL) Scheme() Scheme {
	return u.scheme
}

// Indicates whether this URL points to a HTTP resource.
func (u AbsoluteURL) IsHTTP() bool {
	return u.scheme.IsHTTP()
}

// Indicates whether this URL points to a file.
func (u AbsoluteURL) IsFile() bool {
	return u.scheme.IsFile()
}

// Indicates whether this URL points to a cloud resource.
func (u AbsoluteURL) IsCloud() bool {
	return u.scheme.IsCloud()
}

// Converts the URL to a filepath, if it's a file URL.
func (u AbsoluteURL) ToFilepath() string {
	if !u.IsFile() {
		return ""
	}
	p := u.url.Path
	// Strip the root slash of a Windows drive path: file:///C:/dir is the path C:/dir.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' &&
		(('a' <= p[1] && p[1] <= 'z') || ('A' <= p[1] && p[1] <= 'Z')) {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// Creates a [AbsoluteURL] from its encoded string representation.
func AbsoluteURLFromString(url string) (AbsoluteURL, error) {
	u, err := gurl.Parse(url)
	if err != nil {
		return AbsoluteURL{}, err
	}
	return AbsoluteURLFromGo(u)
}

// Create a [AbsoluteURL] from a Go net/url URL.
func AbsoluteURLFromGo(url *gurl.URL) (AbsoluteURL, error) {
	if !url.IsAbs() {
		return AbsoluteURL{}, errors.New("URL is not absolute")
	}
	scheme := SchemeFromString(url.Scheme)
	if scheme == "" {
		if url.Scheme == "" {
			return AbsoluteURL{}, errors.New("URL has no scheme")
		} else {
			return AbsoluteURL{}, errors.New("URL has an unsupported scheme")
		}
	}

	return AbsoluteURL{url: url, scheme: scheme}, nil
}

/*
According to the EPUB specification, the HREFs in the EPUB package must be valid URLs (so
percent-encoded). Unfortunately, many EPUBs don't follow this rule, and use invalid HREFs such
as `my chapter.html` or `/dir/my chapter.html`.

As a workaround, we assume the HREFs are valid percent-encoded URLs, and fallback to decoded paths
if we can't parse the URL.
*/
func FromEPUBHref(href string) (URL, error) {
	u, err := URLFromString(href)
	if err != nil {
		return URLFromDecodedPath(href)
	}
	return u, nil
}

// Creates a file URL from a filepath, made absolute against the current working
// directory when relative: a file URL path must be rooted, since resolving relative
// references against it prepends a root slash anyway (RFC 3986 merge), silently
// turning a working-directory-relative path into a file system-absolute one.
func FromFilepath(path string) (URL, error) {
	apath, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	p := filepath.ToSlash(apath)
	// filepath.Abs drops any trailing separator, but in a URL it distinguishes a
	// directory, keeping relative references inside it when resolved against the URL.
	if !strings.HasSuffix(p, "/") &&
		(strings.HasSuffix(path, "/") || strings.HasSuffix(path, string(filepath.Separator))) {
		p += "/"
	}
	// A Windows drive path like C:\dir becomes file:///C:/dir.
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return AbsoluteURLFromGo(&gurl.URL{
		Path:   p,
		Scheme: SchemeFile.String(),
	})
}

func FromLocalFile(file *os.File) (URL, error) {
	apath, err := filepath.Abs(file.Name())
	if err != nil {
		return nil, err
	}
	return FromFilepath(apath)
}
