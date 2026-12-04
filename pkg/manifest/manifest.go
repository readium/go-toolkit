package manifest

import (
	"encoding/json"
	gurl "net/url"
	"slices"

	"github.com/pkg/errors"
	"github.com/readium/go-toolkit/pkg/internal/extensions"
	"github.com/readium/go-toolkit/pkg/mediatype"
	"github.com/readium/go-toolkit/pkg/util/url"
)

const WebpubManifestContext = "https://readium.org/webpub-manifest/context.jsonld"

// Manifest Main structure for a publication
type Manifest struct {
	Context         Strings                  `json:"@context,omitempty"`
	Metadata        Metadata                 `json:"metadata"`
	Links           LinkList                 `json:"links"`
	ReadingOrder    LinkList                 `json:"readingOrder,omitempty"`
	Resources       LinkList                 `json:"resources,omitempty"` //Replaces the manifest but less redundant
	TableOfContents LinkList                 `json:"toc,omitempty"`
	Subcollections  PublicationCollectionMap `json:"-"` //Extension point for collections that shouldn't show up in the manifest
}

// Returns whether this manifest conforms to the given Readium Web Publication Profile.
func (m Manifest) ConformsTo(profile Profile) bool {
	if len(m.ReadingOrder) == 0 {
		return false
	}

	// Maybe we shouldn't trust the author of a WebPub? Who knows
	if slices.Contains(m.Metadata.ConformsTo, profile) {
		return true
	}

	switch profile {
	case ProfileAudiobook:
		// Note that we aren't checking for duration or bitrate as the profile requires
		return m.ReadingOrder.AllAreAudio()
	case ProfileDivina:
		return m.ReadingOrder.AllAreBitmap()
	case ProfileEPUB:
		// EPUB needs to be explicitly indicated in `conformsTo`, otherwise it could be a regular Web Publication.
		if slices.Contains(m.Metadata.ConformsTo, ProfileEPUB) && m.ReadingOrder.AllAreHTML() {
			return true
		}
	case ProfilePDF:
		return m.ReadingOrder.AllMatchMediaType(&mediatype.PDF)
	}
	return false
}

// Finds the first [Link] with the given href in the manifest's links.
// Searches through (in order) the reading order, resources and links recursively following alternate and children links.
// If there's no match, tries again after removing any query parameter and anchor from the given href.
func (m Manifest) LinkWithHref(href url.URL) *Link {
	if href == nil {
		return nil
	}
	href = href.Normalize()

	find := func(href url.URL) *Link {
		target := href.String()
		targetPath := href.Path()
		targetNoFragment := href.Fragment() == ""
		var targetQuery gurl.Values
		queryParsed := false
		getQuery := func() gurl.Values {
			if !queryParsed {
				targetQuery = href.Raw().Query()
				queryParsed = true
			}
			return targetQuery
		}

		var deepLinkWithHref func(ll LinkList) *Link
		deepLinkWithHref = func(ll LinkList) *Link {
			for i := range ll {
				l := &ll[i]
				u := l.URL(nil, nil)
				if u == nil {
					continue
				}
				nu := u.Normalize()
				if nu.String() == target {
					c := *l
					return &c
				}
				// Check if they have the same relative path after resolving,
				// and no fragment, meaning only the query could be different.
				if targetNoFragment && nu.Path() == targetPath {
					if l.Href.IsTemplated() {
						if l.Href.parametersIn(getQuery()) {
							c := *l
							return &c
						}
					} else if nuRaw := nu.Raw(); nuRaw.RawQuery != "" && href.Raw().RawQuery != "" {
						nuQuery := nuRaw.Query()
						if len(nuQuery) > 0 {
							q := getQuery()
							if len(q) > 0 {
								matches := true
								for k, v := range nuQuery {
									slices.Sort(v)
									if qv, ok := q[k]; ok {
										if len(qv) > 1 {
											slices.Sort(qv)
											if !slices.Equal(qv, v) {
												matches = false
												break
											}
										} else if qv[0] != v[0] {
											matches = false
											break
										}
									} else {
										matches = false
										break
									}
								}
								if matches {
									c := *l
									return &c
								}
							}
						}
					}
				}

				if link := deepLinkWithHref(l.Alternates); link != nil {
					return link
				}
				if link := deepLinkWithHref(l.Children); link != nil {
					return link
				}
			}
			return nil
		}

		if l := deepLinkWithHref(m.ReadingOrder); l != nil {
			return l
		}
		if l := deepLinkWithHref(m.Resources); l != nil {
			return l
		}
		if l := deepLinkWithHref(m.Links); l != nil {
			return l
		}
		return nil
	}

	if l := find(href); l != nil {
		return l
	}

	broaderHref := href.RemoveFragment().RemoveQuery()
	if !broaderHref.Equivalent(href) {
		if l := find(broaderHref); l != nil {
			return l
		}
	}
	return nil
}

// Finds the first [Link] with the given relation in the manifest's links.
func (m Manifest) LinkWithRel(rel string) *Link {
	if rel := m.ReadingOrder.FirstWithRel(rel); rel != nil {
		return rel
	}

	if rel := m.Resources.FirstWithRel(rel); rel != nil {
		return rel
	}

	if rel := m.Links.FirstWithRel(rel); rel != nil {
		return rel
	}

	return nil
}

// Finds all [Link]s having the given [rel] in the manifest's links.
func (m Manifest) LinksWithRel(rel string) []Link {
	r1 := m.ReadingOrder.FilterByRel(rel)
	r2 := m.Resources.FilterByRel(rel)
	r3 := m.Links.FilterByRel(rel)

	res := make([]Link, 0, len(r1)+len(r2)+len(r3))
	res = append(res, r1...)
	res = append(res, r2...)
	res = append(res, r3...)

	return res
}

// Creates a new [Locator] object from a [Link] to a resource of this manifest.
// Returns nil if the resource is not found in this manifest.
func (m Manifest) LocatorFromLink(link Link) *Locator {
	url := link.URL(nil, nil)
	fragment := url.Fragment()
	url = url.RemoveFragment()

	resourceLink := m.LinkWithHref(url)
	if resourceLink == nil {
		return nil
	}
	mediaType := resourceLink.MediaType
	if mediaType == nil {
		return nil
	}

	l := &Locator{
		Href:      url,
		MediaType: *mediaType,
		Title:     resourceLink.Title,
	}

	if l.Title == "" {
		l.Title = link.Title
	}

	if fragment != "" {
		l.Locations.Fragments = []string{fragment}
	} else {
		var p float64
		l.Locations.Progression = &p
	}

	return l
}

// MaxManifestSize is the size limit of the Readium Web Publication Manifests
// read into memory, far above the size of legitimate ones (manifests listing
// thousands of resources weigh a few megabytes). It bounds the bytes read,
// not the memory taken to decode and parse them. Decoding a manifest into
// maps takes up to about 75 bytes for each of its bytes (objects of one
// member, nested), and [ManifestFromJSON] keeps up to 150 (a list of
// contributors given as empty strings, each a [Contributor] and the map of
// its [LocalizedString]): such a list, decoded and parsed, takes about 190
// bytes for each of its bytes, some 6 GiB for a manifest at the limit.
const MaxManifestSize = extensions.MaxDocumentSize

func filterWithMediaType(links LinkList) LinkList {
	nUntyped := 0
	for i := range links {
		if links[i].MediaType == nil {
			nUntyped++
		}
	}
	if nUntyped == 0 {
		if links == nil {
			return LinkList{}
		}
		return links
	}
	typed := make(LinkList, 0, len(links)-nUntyped)
	for _, link := range links {
		if link.MediaType != nil {
			typed = append(typed, link)
		}
	}
	return typed
}

// Parses a [Manifest] from its RWPM JSON representation.
//
// Unlike the parsers of the objects it holds, which return nil for a nil
// object, it returns an error: a manifest is never optional, and a nil one is
// e.g. the JSON document "null".
//
// TODO log [warnings] ?
// https://readium.org/webpub-manifest/
// https://readium.org/webpub-manifest/schema/publication.schema.json
func ManifestFromJSON(rawJson map[string]any, packaged bool) (*Manifest, error) {
	if rawJson == nil {
		return nil, errors.New("manifest is not a JSON object")
	}

	// Parse links once before metadata so invalid links are reported first.
	rawLinks, _ := rawJson["links"].([]any)
	links, err := LinksFromJSONArray(rawLinks)
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling 'links'")
	}

	manifest := new(Manifest)

	// Context
	contexts, err := parseSliceOrString(rawJson["@context"], true)
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling '@context'")
	}
	if len(contexts) > 0 {
		manifest.Context = contexts
	}

	// Metadata
	rmt, ok := rawJson["metadata"].(map[string]any)
	if !ok || rmt == nil {
		return nil, errors.New("'metadata' JSON object is required")
	}
	metadata, err := MetadataFromJSON(rmt)
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling 'metadata'")
	}
	manifest.Metadata = *metadata

	// Links
	for i, link := range links {
		if packaged && extensions.Contains(link.Rels, "self") {
			newRels := make([]string, 0, len(link.Rels)) // Same total length as original
			newRels = append(newRels, "alternate")
			for _, rel := range link.Rels {
				if rel == "self" {
					continue
				}
				newRels = append(newRels, rel)
			}
			links[i].Rels = newRels
		}
	}
	manifest.Links = links

	// ReadingOrder
	readingOrderRaw, ok := rawJson["readingOrder"].([]any)
	if !ok {
		// [readingOrder] used to be [spine], so we parse [spine] as a fallback.
		readingOrderRaw, ok = rawJson["spine"].([]any)
		if !ok {
			return nil, errors.New("Manifest has no valid 'readingOrder' or 'spine'")
		}
	}
	readingOrder, err := resourceLinksFromJSONArray(readingOrderRaw)
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling reading order")
	}
	manifest.ReadingOrder = filterWithMediaType(readingOrder)

	// Resources
	resourcesRaw, ok := rawJson["resources"].([]any)
	if ok {
		resources, err := resourceLinksFromJSONArray(resourcesRaw)
		if err != nil {
			return nil, errors.Wrap(err, "failed unmarshalling 'resources'")
		}
		manifest.Resources = filterWithMediaType(resources)
	}

	// TOC
	tocRaw, ok := rawJson["toc"].([]any)
	if ok {
		toc, err := LinksFromJSONArray(tocRaw)
		if err != nil {
			return nil, errors.Wrap(err, "failed unmarshalling 'toc'")
		}
		manifest.TableOfContents = toc
	}

	// Delete above vals so that we can put everything else in subcollections
	for _, v := range []string{
		"@context", "metadata", "links", "readingOrder", "spine", "resources", "toc",
	} {
		delete(rawJson, v)
	}

	// Parses subcollections from the remaining JSON properties.
	pcm, err := PublicationCollectionsFromJSON(rawJson)
	if err != nil {
		return nil, errors.Wrap(err, "failed unmarshalling remaining manifest data as subcollections of type PublicationCollectionMap")
	}
	if pcm != nil {
		manifest.Subcollections = pcm
	}

	return manifest, nil
}

func (m *Manifest) UnmarshalJSON(b []byte) error {
	// JSON null leaves the manifest as it is, as encoding/json does for the
	// types it decodes itself.
	if string(b) == "null" {
		return nil
	}
	var object map[string]any
	err := json.Unmarshal(b, &object)
	if err != nil {
		return err
	}
	fm, err := ManifestFromJSON(object, false)
	if err != nil {
		return err
	}
	*m = *fm
	return nil
}

func (m Manifest) ToMap(selfLink *Link) map[string]any {
	res := make(map[string]any)
	if len(m.Context) > 1 {
		res["@context"] = m.Context
	} else if len(m.Context) == 1 {
		res["@context"] = m.Context[0]
	} else {
		res["@context"] = WebpubManifestContext
	}
	res["metadata"] = m.Metadata
	if selfLink != nil {
		newList := make(LinkList, len(m.Links)+1)
		copy(newList, m.Links)
		newList[len(newList)-1] = *selfLink
		res["links"] = newList
	} else if len(m.Links) > 0 {
		res["links"] = m.Links
	}
	res["readingOrder"] = m.ReadingOrder
	if len(m.Resources) > 0 {
		res["resources"] = m.Resources
	}
	if len(m.TableOfContents) > 0 {
		res["toc"] = m.TableOfContents
	}
	appendPublicationCollectionToJSON(m.Subcollections, res)
	return res
}

func (m Manifest) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.ToMap(nil))
}

/*

type Internal struct {
	Name  string
	Value interface{}
}

// GetCover return the link for the cover
func (publication *Manifest) GetCover() (Link, error) {
	return publication.searchLinkByRel("cover")
}

// GetNavDoc return the link for the navigation document
func (publication *Manifest) GetNavDoc() (Link, error) {
	return publication.searchLinkByRel("contents")
}

// AddLink Add link in publication link self or search
func (publication *Manifest) AddLink(typeLink string, rel []string, url string, templated bool) {
	link := Link{
		Href: url,
		Type: typeLink,
	}
	if len(rel) > 0 {
		link.Rels = rel
	}

	if templated {
		link.Templated = true
	}

	publication.Links = append(publication.Links, link)
}

// AddLCPPassphrase function to add internal metadata for decrypting LCP resources
func (publication *Manifest) AddLCPPassphrase(passphrase string) {
	publication.Internal = append(publication.Internal, Internal{Name: "lcp_passphrase", Value: passphrase})
}

// AddLCPHash function to add internal metadata for decrypting LCP resources
func (publication *Manifest) AddLCPHash(token []byte) {
	publication.AddToInternal("lcp_hash_passphrase", token)
}

func (publication *Manifest) findFromInternal(key string) Internal {
	for _, data := range publication.Internal {
		if data.Name == key {
			return data
		}
	}
	return Internal{}
}

// GetStringFromInternal get data store in internal struct in string
func (publication *Manifest) GetStringFromInternal(key string) string {

	data := publication.findFromInternal(key)
	if data.Name != "" {
		return data.Value.(string)
	}
	return ""
}

// GetBytesFromInternal get data store in internal structure in byte
func (publication *Manifest) GetBytesFromInternal(key string) []byte {

	data := publication.findFromInternal(key)
	if data.Name != "" {
		return data.Value.([]byte)
	}
	return []byte("")
}

// AddToInternal push data to internal struct in publication
func (publication *Manifest) AddToInternal(key string, value interface{}) {
	publication.Internal = append(publication.Internal, Internal{Name: key, Value: value})
}

// GetLCPJSON return the raw lcp license json from META-INF/license.lcpl
// if the data is present else return emtpy string
func (publication *Manifest) GetLCPJSON() []byte {
	data := publication.GetBytesFromInternal("lcpl")

	return data
}

// GetPreFetchResources select resources that match media type we want to
// prefetch with the manifest
func (publication *Manifest) GetPreFetchResources() []Link {
	var resources []Link

	mediaTypes := []string{"text/css", "application/vnd.ms-opentype", "text/javascript"}

	for _, l := range publication.Resources {
		for _, m := range mediaTypes {
			if l.Type == m {
				resources = append(resources, l)
			}
		}
	}

	return resources
}

//TransformLinkToFullURL concatenate a base url to all links
func (publication *Manifest) TransformLinkToFullURL(baseURL string) {

	for i := range publication.ReadingOrder {
		if !(strings.Contains(publication.ReadingOrder[i].Href, "http://") || strings.Contains(publication.ReadingOrder[i].Href, "https://")) {
			publication.ReadingOrder[i].Href = baseURL + publication.ReadingOrder[i].Href
		}
	}

	for i := range publication.Resources {
		if !(strings.Contains(publication.Resources[i].Href, "http://") || strings.Contains(publication.Resources[i].Href, "https://")) {
			publication.Resources[i].Href = baseURL + publication.Resources[i].Href
		}
	}

	for i := range publication.TableOfContents {
		if !(strings.Contains(publication.TableOfContents[i].Href, "http://") || strings.Contains(publication.TableOfContents[i].Href, "https://")) {
			publication.TableOfContents[i].Href = baseURL + publication.TableOfContents[i].Href
		}
	}
}

*/
