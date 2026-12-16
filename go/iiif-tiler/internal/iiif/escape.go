package iiif

import "strings"

// RubyURIEscape ports Ruby's URI.escape (URI::DEFAULT_PARSER.escape, RFC 2396)
// as the iiif_s3 gem uses it (D15). Every byte outside
// A-Za-z0-9 -_.!~*'();/?:@&=+$,[] becomes %XX with uppercase hex, one per
// UTF-8 byte. '%' is escaped too, so escaped input is escaped again.
func RubyURIEscape(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if rubyURISafe(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}

func rubyURISafe(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("-_.!~*'();/?:@&=+$,[]", c) >= 0
}
