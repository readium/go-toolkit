// Copyright 2013 Joshua Tacoma. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package uritemplates is a level 3 implementation of RFC 6570 (URI
// Template, http://tools.ietf.org/html/rfc6570).
// uritemplates does not support composite values (in Go: slices or maps)
// and so does not qualify as a level 4 implementation.
package uritemplates

import (
	"errors"
	"strconv"
	"strings"
)

const upperhex = "0123456789ABCDEF"

func ishex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func isUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '-' || c == '.' || c == '_' || c == '~'
}

func isReserved(c byte) bool {
	switch c {
	case ':', '/', '?', '#', '[', ']', '@', '!', '$', '&', '\'', '(', ')', '*', '+', ',', ';', '=':
		return true
	}
	return false
}

func validName(name string) bool {
	if len(name) == 0 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.':
		case c == '%' && i+2 < len(name) && ishex(name[i+1]) && ishex(name[i+2]):
			i += 2
		default:
			return false
		}
	}
	return true
}

// pairWriter writes escaped and unescaped template expansions, allocating a
// second builder only if an escaped value diverges from its raw form.
type pairWriter struct {
	escaped   strings.Builder
	unescaped strings.Builder
	split     bool
}

func (w *pairWriter) Write(s string) {
	w.escaped.WriteString(s)
	if w.split {
		w.unescaped.WriteString(s)
	}
}

func (w *pairWriter) Escape(s string, allowReserved bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		keep := isUnreserved(c) || (allowReserved && isReserved(c))
		if keep {
			w.escaped.WriteByte(c)
			if w.split {
				w.unescaped.WriteByte(c)
			}
			continue
		}
		if !w.split {
			w.split = true
			w.unescaped.Grow(w.escaped.Len() + len(s) - i)
			w.unescaped.WriteString(w.escaped.String())
		}
		w.unescaped.WriteByte(c)
		w.escaped.WriteByte('%')
		w.escaped.WriteByte(upperhex[c>>4])
		w.escaped.WriteByte(upperhex[c&0x0f])
	}
}

func (w *pairWriter) Escaped() string {
	return w.escaped.String()
}

func (w *pairWriter) Unescaped() string {
	if !w.split {
		return w.escaped.String()
	}
	return w.unescaped.String()
}

type templatePart struct {
	first         string
	sep           string
	named         bool
	ifemp         string
	allowReserved bool
}

type templateTerm struct {
	name     string
	explode  bool
	truncate int
}

func literalLength(rawTemplate string) int {
	n := 0
	rest := rawTemplate
	for {
		lit, after, ok := strings.Cut(rest, "{")
		n += len(lit)
		if !ok {
			return n
		}
		_, afterClose, closed := strings.Cut(after, "}")
		if !closed {
			return n
		}
		rest = afterClose
	}
}

func walk(rawTemplate string, literal func(string), term func(op templatePart, t templateTerm, i int) bool) error {
	firstLit, rest, hasExpr := strings.Cut(rawTemplate, "{")
	if strings.Contains(firstLit, "}") {
		return errors.New("unexpected }")
	}
	if firstLit != "" {
		literal(firstLit)
	}
	for hasExpr {
		expression, afterClose, closed := strings.Cut(rest, "}")
		if !closed {
			return errors.New("malformed template")
		}
		nextLit, nextRest, more := strings.Cut(afterClose, "{")
		if strings.Contains(nextLit, "}") {
			return errors.New("malformed template")
		}
		if expression == "" {
			return errors.New("empty expression")
		}
		op, list := parseOperator(expression)
		idx := 0
		for {
			rawTerm, rem, hasComma := strings.Cut(list, ",")
			parsed, err := parseTerm(rawTerm)
			if err != nil {
				return err
			}
			if !term(op, parsed, idx) {
				return nil
			}
			idx++
			if !hasComma {
				break
			}
			list = rem
		}
		if nextLit != "" {
			literal(nextLit)
		}
		rest, hasExpr = nextRest, more
	}
	return nil
}

func parseOperator(expression string) (result templatePart, list string) {
	switch expression[0] {
	case '+':
		result.sep = ","
		result.allowReserved = true
		return result, expression[1:]
	case '.':
		result.first = "."
		result.sep = "."
		return result, expression[1:]
	case '/':
		result.first = "/"
		result.sep = "/"
		return result, expression[1:]
	case ';':
		result.first = ";"
		result.sep = ";"
		result.named = true
		return result, expression[1:]
	case '?':
		result.first = "?"
		result.sep = "&"
		result.named = true
		result.ifemp = "="
		return result, expression[1:]
	case '&':
		result.first = "&"
		result.sep = "&"
		result.named = true
		result.ifemp = "="
		return result, expression[1:]
	case '#':
		result.first = "#"
		result.sep = ","
		result.allowReserved = true
		return result, expression[1:]
	default:
		result.sep = ","
		return result, expression
	}
}

func parseTerm(term string) (result templateTerm, err error) {
	if strings.HasSuffix(term, "*") {
		result.explode = true
		term = term[:len(term)-1]
	}
	name, prefix, hasColon := strings.Cut(term, ":")
	if !hasColon {
		result.name = term
	} else if !strings.Contains(prefix, ":") {
		result.name = name
		var parsed int64
		parsed, err = strconv.ParseInt(prefix, 10, 0)
		result.truncate = int(parsed)
	} else {
		result.name = name
		err = errors.New("multiple colons in same term")
	}
	if !validName(result.name) {
		err = errors.New("not a valid name: " + result.name)
	}
	if result.explode && result.truncate > 0 {
		err = errors.New("both explode and prefix modifiers on same term")
	}
	return result, err
}

func (tp templatePart) expandName(w *pairWriter, name string, empty bool) {
	if tp.named {
		w.Write(name)
		if empty {
			w.Write(tp.ifemp)
		} else {
			w.Write("=")
		}
	}
}

func (tp templatePart) expandString(w *pairWriter, t templateTerm, s string) {
	if len(s) > t.truncate && t.truncate > 0 {
		s = s[:t.truncate]
	}
	tp.expandName(w, t.name, len(s) == 0)
	w.Escape(s, tp.allowReserved)
}
