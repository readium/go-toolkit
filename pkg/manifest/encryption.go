package manifest

import (
	"encoding/json"
	"errors"
)

// Encryption contains metadata from encryption xml
type Encryption struct {
	Scheme         string `json:"scheme,omitempty"`
	Profile        string `json:"profile,omitempty"`
	Algorithm      string `json:"algorithm,omitempty"`
	Compression    string `json:"compression,omitempty"`
	OriginalLength int64  `json:"originalLength,omitempty"`
}

func EncryptionFromJSON(rawJson map[string]any) (*Encryption, error) {
	if rawJson == nil {
		return nil, nil
	}

	e := encryptionFromJSON(rawJson)
	if e.Algorithm == "" {
		return nil, errors.New("[algorithm] is required") // TODO warning
	}
	return e, nil
}

// encryptionFromJSON parses an encryption object as [EncryptionFromJSON] does,
// but leaves the algorithm empty when it is missing.
func encryptionFromJSON(rawJson map[string]any) *Encryption {
	if rawJson == nil {
		return nil
	}
	e := &Encryption{
		Algorithm:      parseOptString(rawJson["algorithm"]),
		Compression:    parseOptString(rawJson["compression"]),
		OriginalLength: parseOptLength(rawJson["originalLength"]),
		Profile:        parseOptString(rawJson["profile"]),
		Scheme:         parseOptString(rawJson["scheme"]),
	}
	if e.OriginalLength == 0 {
		e.OriginalLength = parseOptLength(rawJson["original-length"])
	}
	return e
}

func (e *Encryption) UnmarshalJSON(data []byte) error {
	var d any
	err := json.Unmarshal(data, &d)
	if err != nil || d == nil {
		return err
	}

	mp, ok := d.(map[string]any)
	if !ok {
		return errors.New("encryption object not a map with string keys")
	}

	fe, err := EncryptionFromJSON(mp)
	if err != nil || fe == nil {
		return err
	}
	*e = *fe
	return nil
}

func (m Encryption) ToMap() map[string]any {
	mp := make(map[string]any)
	mp["algorithm"] = m.Algorithm
	if m.Compression != "" {
		mp["compression"] = m.Compression
	}
	if m.OriginalLength != 0 {
		mp["originalLength"] = m.OriginalLength
	}
	if m.Profile != "" {
		mp["profile"] = m.Profile
	}
	if m.Scheme != "" {
		mp["scheme"] = m.Scheme
	}
	return mp
}
