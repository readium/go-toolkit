// Copyright 2016 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package uritemplates

// Expand parses then expands a URI template with a set of values to produce
// the resultant URI. Two forms of the result are returned: one with all the
// elements escaped, and one with the elements unescaped.
func Expand(path string, values map[string]string) (escaped, unescaped string, err error) {
	var w pairWriter
	w.escaped.Grow(literalLength(path))
	first := true
	err = walk(path, w.Write, func(op templatePart, term templateTerm, idx int) bool {
		if idx == 0 {
			first = true
		}
		value, exists := values[term.name]
		if !exists {
			return true
		}
		if first {
			w.Write(op.first)
			first = false
		} else {
			w.Write(op.sep)
		}
		op.expandString(&w, term, value)
		return true
	})
	if err != nil {
		return "", "", err
	}
	return w.Escaped(), w.Unescaped(), nil
}

// Values returns the names of the variables in the URI template.
func Values(path string) ([]string, error) {
	parts := []string{}
	err := EachValue(path, func(name string) bool {
		parts = append(parts, name)
		return true
	})
	if err != nil {
		return []string{}, err
	}
	return parts, nil
}

// EachValue calls yield with the name of each variable in the URI template, in
// the order [Values] lists them, until yield returns false.
func EachValue(path string, yield func(name string) bool) error {
	return walk(path, func(string) {}, func(_ templatePart, t templateTerm, _ int) bool {
		return yield(t.name)
	})
}
