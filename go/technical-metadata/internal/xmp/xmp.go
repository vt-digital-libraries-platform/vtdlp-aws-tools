// Package xmp reads simple properties from an XMP packet (TIFF tag 700)
// without a full RDF parse. It handles the two forms writers use for a
// simple property: an attribute (aux:Firmware="...") and an element
// (<aux:Firmware>...</aux:Firmware>).
package xmp

import (
	"bytes"
	"html"
	"strings"
)

// Get returns the value of the simple property name (a qualified name
// such as "aux:Firmware"), or "" when the packet does not have it.
func Get(packet []byte, name string) string {
	if v, ok := attribute(packet, name); ok {
		return v
	}
	v, _ := element(packet, name)
	return v
}

func attribute(p []byte, name string) (string, bool) {
	key := []byte(name + `="`)
	for i := 0; ; {
		j := bytes.Index(p[i:], key)
		if j < 0 {
			return "", false
		}
		at := i + j
		i = at + len(key)
		if !startsName(p, at) {
			continue // e.g. aux:LensSerialNumber when looking for aux:SerialNumber
		}
		end := bytes.IndexByte(p[i:], '"')
		if end < 0 {
			return "", false
		}
		return unescape(p[i : i+end]), true
	}
}

func element(p []byte, name string) (string, bool) {
	open, closing := []byte("<"+name+">"), []byte("</"+name+">")
	i := bytes.Index(p, open)
	if i < 0 {
		return "", false
	}
	i += len(open)
	end := bytes.Index(p[i:], closing)
	if end < 0 {
		return "", false
	}
	v := p[i : i+end]
	if bytes.IndexByte(v, '<') >= 0 {
		return "", false // structured value (rdf:Seq etc.), not a simple property
	}
	return unescape(v), true
}

// startsName reports whether the name at p[at:] starts a new token.
func startsName(p []byte, at int) bool {
	if at == 0 {
		return true
	}
	switch p[at-1] {
	case ' ', '\t', '\n', '\r', '<':
		return true
	}
	return false
}

func unescape(b []byte) string { return strings.TrimSpace(html.UnescapeString(string(b))) }
