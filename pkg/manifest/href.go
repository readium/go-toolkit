package manifest

import (
	gurl "net/url"

	"github.com/readium/go-toolkit/pkg/util/url"
	"github.com/readium/go-toolkit/pkg/util/url/uritemplates"
)

// An hypertext reference points to a resource in a [Publication].
// It is potentially templated, use [Resolve] to get the actual URL.
type HREF struct {
	// Only one of these two is set in an instance.
	href     url.URL
	template string
}

// Creates an [HREF] from a valid URL.
func NewHREF(href url.URL) HREF {
	return HREF{href: href}
}

// Proxy for NewHREFFromString which panics if the URL is invalid.
func MustNewHREFFromString(href string, templated bool) HREF {
	h, err := NewHREFFromString(href, templated)
	if err != nil {
		panic(err)
	}
	return h
}

// Creates an [HREF] from a valid URL or URL template (RFC 6570).
// `templated` Indicates whether [href] is a URL template.
func NewHREFFromString(href string, templated bool) (HREF, error) {
	// An empty template is no template: an HREF tells one by its text, and
	// one made templated from "" would have no URL at all.
	if templated && href != "" {
		// Check that the produced URL is valid
		eurl, _, err := uritemplates.Expand(href, nil)
		if err != nil {
			return HREF{}, err
		}
		_, err = url.URLFromString(eurl)
		if err != nil {
			return HREF{}, err
		}
		return HREF{
			template: href,
		}, nil
	}
	u, err := url.URLFromString(href)
	if err != nil {
		return HREF{}, err
	}
	return NewHREF(u), nil
}

// Returns the URL represented by this HREF, resolved to the given [base] URL.
// If the HREF is a template, the [parameters] are used to expand it according to RFC 6570.
//
// Parameters that make the template expand to something that is not a URL (with
// a reserved expansion "{+x}" and x set to ":a", for instance), or that could
// make it longer than [MaxManifestSize] (a value written for each of many
// references to it), are left out: the template is then expanded without
// parameters, as it is when there are none. A caller that needs to tell expands
// the template with [uritemplates.Expand] and parses the result with
// [url.URLFromString] itself.
func (h HREF) Resolve(base url.URL, parameters map[string]string) url.URL {
	if h.IsTemplated() {
		u := h.expand(parameters)
		if base == nil {
			return u
		}
		return base.Resolve(u)
	}
	if base == nil {
		return h.href
	}
	return base.Resolve(h.href)
}

func (h HREF) expand(parameters map[string]string) url.URL {
	if len(parameters) > 0 && expansionFits(h.template, parameters) {
		if exp, _, err := uritemplates.Expand(h.template, parameters); err == nil {
			if u, err := url.URLFromString(exp); err == nil {
				return u
			}
		}
	}
	exp, _, err := uritemplates.Expand(h.template, nil)
	if err == nil {
		if u, err := url.URLFromString(exp); err == nil {
			return u
		}
	}
	empty, _ := url.RelativeURLFromString("")
	return empty
}

func expansionFits(template string, parameters map[string]string) bool {
	n := len(template)
	err := uritemplates.EachValue(template, func(name string) bool {
		if v, ok := parameters[name]; ok {
			n += len(name) + 2 + 3*len(v)
		}
		return n <= MaxManifestSize
	})
	return err == nil && n <= MaxManifestSize
}

func (h HREF) parametersIn(query gurl.Values) bool {
	if !h.IsTemplated() {
		return false
	}
	hasAny := false
	allPresent := true
	err := uritemplates.EachValue(h.template, func(name string) bool {
		hasAny = true
		if !query.Has(name) {
			allPresent = false
			return false
		}
		return true
	})
	return err == nil && hasAny && allPresent
}

// Indicates whether this HREF is templated.
func (h HREF) IsTemplated() bool {
	return h.template != ""
}

// List of URI template parameter keys, if the HREF is templated.
func (h HREF) Parameters() []string {
	if h.IsTemplated() {
		v, _ := uritemplates.Values(h.template)
		return v
	}
	return []string{}
}

// Resolves the receiver HREF to the given [baseUrl].
func (h HREF) ResolveTo(baseURL url.URL) HREF {
	if h.IsTemplated() {
		// WARNING: Cannot safely resolve a URI template to a base URL before expanding it
	} else {
		h.href = baseURL.Resolve(h.href)
	}
	return h
}

func (h HREF) String() string {
	if h.IsTemplated() {
		return h.template
	}
	if h.href == nil {
		return ""
	}
	return h.href.String()
}
