package manifest

import (
	"encoding/json"

	"github.com/pkg/errors"
)

// Subject
// https://github.com/readium/webpub-manifest/tree/master/contexts/default#subjects
// https://github.com/readium/webpub-manifest/blob/master/schema/subject-object.schema.json
type Subject struct {
	LocalizedName   LocalizedString  `json:"name"`
	LocalizedSortAs *LocalizedString `json:"sortAs,omitempty"`
	Scheme          string           `json:"scheme,omitempty"`
	Code            string           `json:"code,omitempty"`
	Links           LinkList         `json:"links,omitempty"`
}

func (s Subject) Name() string {
	return s.LocalizedName.String()
}

func (s Subject) SortAs() string {
	if s.LocalizedSortAs == nil {
		return ""
	}
	return s.LocalizedSortAs.String()
}

// Parses a [Subject] from its RWPM JSON representation.
// A subject can be parsed from a single string, or a full-fledged object.
// The [links]' href and their children's will be normalized recursively using the provided [normalizeHref] closure.
func SubjectFromJSON(rawJson any) (*Subject, error) {
	if rawJson == nil {
		return nil, nil
	}
	s, err := subjectFromJSON(rawJson)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// subjectFromJSON parses a subject that isn't null, as [SubjectFromJSON] does.
// It returns the subject rather than a pointer to a copy of its own, so that a
// list stores it without allocating it twice.
func subjectFromJSON(rawJson any) (Subject, error) {
	switch rjs := rawJson.(type) {
	case string:
		return Subject{LocalizedName: NewLocalizedStringFromString(rjs)}, nil
	case map[string]any:
		localizedName, err := LocalizedStringFromJSON(rjs["name"])
		if err != nil {
			return Subject{}, errors.Wrap(err, "failed parsing Subject 'name' as LocalizedString")
		}

		s := Subject{
			LocalizedName: *localizedName,
			Scheme:        parseOptString(rjs["scheme"]),
			Code:          parseOptString(rjs["code"]),
		}

		// sortAs
		lsr, ok := rjs["sortAs"]
		if ok {
			localizedSortAs, err := LocalizedStringFromJSON(lsr)
			if err != nil {
				return Subject{}, errors.Wrap(err, "failed parsing Subject 'sortAs' as LocalizedString")
			}
			s.LocalizedSortAs = localizedSortAs
		}

		// links
		lln, ok := rjs["links"].([]any)
		if ok {
			links, err := LinksFromJSONArray(lln)
			if err != nil {
				return Subject{}, errors.Wrap(err, "failed parsing Subject 'links'")
			}
			s.Links = links
		}

		return s, nil
	default:
		return Subject{}, errors.New("Subject has invalid JSON object")
	}
}

// Creates a list of [Subject] from its RWPM JSON representation.
// The [links]' href and their children's will be normalized recursively using the provided [normalizeHref] closure.
func SubjectFromJSONArray(rawJsonArray any) ([]Subject, error) {
	var subjects []Subject
	switch rjx := rawJsonArray.(type) {
	case []any:
		subjects = make([]Subject, 0, countParsable(rjx, "name"))
		for i, entry := range rjx {
			if entry == nil {
				continue
			}
			rs, err := subjectFromJSON(entry)
			if err != nil {
				return nil, errors.Wrapf(err, "failed unmarshalling Subject at position %d", i)
			}
			subjects = append(subjects, rs)
		}
	default:
		if rawJsonArray != nil {
			s, err := subjectFromJSON(rawJsonArray)
			if err != nil {
				return nil, err
			}
			subjects = []Subject{s}
		}
	}
	return subjects, nil
}

func (s *Subject) UnmarshalJSON(data []byte) error {
	// JSON null leaves the subject as it is, as encoding/json does for the
	// types it decodes itself.
	if string(data) == "null" {
		return nil
	}
	var object any
	err := json.Unmarshal(data, &object)
	if err != nil {
		return err
	}
	fs, err := SubjectFromJSON(object)
	if err != nil || fs == nil {
		return err
	}
	*s = *fs
	return nil
}

func (s Subject) MarshalJSON() ([]byte, error) {
	if s.LocalizedSortAs == nil && s.Scheme == "" && s.Code == "" && len(s.Links) == 0 {
		// If everything but name is empty, Subject can be just a name
		return json.Marshal(s.LocalizedName)
	}
	type alias Subject // Prevent infinite recursion
	return json.Marshal(alias(s))
}
