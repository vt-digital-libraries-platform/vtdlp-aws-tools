// Package xmp reads simple properties, structs and xmpMM:History events
// from an XMP packet (TIFF tag 700) without a full RDF parse. It handles
// the two forms writers use for a simple property or struct field: an
// attribute (aux:Firmware="...") and an element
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

// Struct returns the whole element name (a qualified name such as
// "xmpMM:DerivedFrom"), open tag to close tag, or nil. Pass the result to
// Get to read the struct's fields, which may be attributes of the open
// tag or child elements.
func Struct(packet []byte, name string) []byte {
	open := []byte("<" + name)
	for i := 0; ; {
		j := bytes.Index(packet[i:], open)
		if j < 0 {
			return nil
		}
		at := i + j
		i = at + len(open)
		if i >= len(packet) {
			return nil
		}
		switch packet[i] {
		case ' ', '\t', '\n', '\r', '>', '/':
		default:
			continue // a longer name with the same prefix
		}
		gt := bytes.IndexByte(packet[i:], '>')
		if gt < 0 {
			return nil
		}
		if packet[i+gt-1] == '/' {
			return packet[at : i+gt+1] // empty element: attributes only
		}
		closing := []byte("</" + name + ">")
		end := bytes.Index(packet[i:], closing)
		if end < 0 {
			return nil
		}
		return packet[at : i+end+len(closing)]
	}
}

// items returns the rdf:li items of the first rdf:Seq or rdf:Bag in s.
func items(s []byte) [][]byte {
	var out [][]byte
	open, closing := []byte("<rdf:li"), []byte("</rdf:li>")
	for i := 0; ; {
		j := bytes.Index(s[i:], open)
		if j < 0 {
			return out
		}
		at := i + j
		i = at + len(open)
		gt := bytes.IndexByte(s[i:], '>')
		if gt < 0 {
			return out
		}
		if s[i+gt-1] == '/' {
			i += gt + 1
			out = append(out, s[at:i])
			continue
		}
		end := bytes.Index(s[i:], closing)
		if end < 0 {
			return out
		}
		i += end + len(closing)
		out = append(out, s[at:i])
	}
}

// Event is one xmpMM:History entry (stEvt: ResourceEvent).
type Event struct {
	Action, When, SoftwareAgent, Changed string
}

// History returns the xmpMM:History events, oldest first.
func History(packet []byte) []Event {
	var out []Event
	for _, li := range items(Struct(packet, "xmpMM:History")) {
		out = append(out, Event{
			Action:        Get(li, "stEvt:action"),
			When:          Get(li, "stEvt:when"),
			SoftwareAgent: Get(li, "stEvt:softwareAgent"),
			Changed:       Get(li, "stEvt:changed"),
		})
	}
	return out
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
