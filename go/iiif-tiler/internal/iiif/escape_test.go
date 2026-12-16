package iiif

import "testing"

func TestRubyURIEscape(t *testing.T) {
	cases := []struct{ in, want string }{
		// Verified against Ruby 2.7 URI::DEFAULT_PARSER.escape (ruby-reference.md §1).
		{"a b/%41/#frag/[x]/é/|\\^`{}\"<>", "a%20b/%2541/%23frag/[x]/%C3%A9/%7C%5C%5E%60%7B%7D%22%3C%3E"},
		// Every reserved/unreserved character is left alone.
		{"https://h.example/a-_.!~*'();/?:@&=+$,[]Z9", "https://h.example/a-_.!~*'();/?:@&=+$,[]Z9"},
		{"", ""},
	}
	for _, c := range cases {
		if got := RubyURIEscape(c.in); got != c.want {
			t.Errorf("RubyURIEscape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
