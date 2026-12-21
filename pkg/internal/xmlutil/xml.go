// Package xmlutil configures XML decoding for publication resources.
package xmlutil

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"github.com/antchfx/xmlquery"
	"golang.org/x/text/encoding/unicode"
)

type charsetReader func(string, io.Reader) (io.Reader, error)

// encoding/xml must be able to read the declaration before it calls
// CharsetReader. Decode BOM-marked UTF-16 up front, then pass the already
// decoded stream through when the declaration names the same encoding.
func input(data []byte, fallback charsetReader) (io.Reader, charsetReader) {
	var order unicode.Endianness
	var name string
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order, name = unicode.LittleEndian, "UTF-16LE"
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order, name = unicode.BigEndian, "UTF-16BE"
	default:
		return bytes.NewReader(data), fallback
	}
	decoder := unicode.UTF16(order, unicode.IgnoreBOM).NewDecoder()
	return decoder.Reader(bytes.NewReader(data[2:])), func(label string, r io.Reader) (io.Reader, error) {
		if !strings.EqualFold(label, "UTF-16") && !strings.EqualFold(label, name) {
			return nil, fmt.Errorf("XML encoding %q conflicts with %s byte order mark", label, name)
		}
		return r, nil
	}
}

// NewDecoder reads UTF-8 or BOM-marked UTF-16 XML as a token stream.
func NewDecoder(data []byte) *xml.Decoder {
	r, charset := input(data, nil)
	decoder := xml.NewDecoder(r)
	decoder.Entity = xml.HTMLEntity
	decoder.CharsetReader = charset
	return decoder
}

// Parse builds an XML tree, using fallback for other declared encodings.
func Parse(data []byte, fallback charsetReader) (*xmlquery.Node, error) {
	r, charset := input(data, fallback)
	return xmlquery.ParseWithOptions(r, xmlquery.ParserOptions{
		Decoder: &xmlquery.DecoderOptions{
			Strict:        true,
			Entity:        xml.HTMLEntity,
			CharsetReader: charset,
		},
	})
}
