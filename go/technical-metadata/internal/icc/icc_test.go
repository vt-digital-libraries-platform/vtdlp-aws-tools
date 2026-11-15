package icc

import (
	"encoding/binary"
	"testing"
)

// build makes a profile with the given tag elements, in order.
func build(tags map[string][]byte, order ...string) []byte {
	be := binary.BigEndian
	b := make([]byte, 128)
	copy(b[36:], "acsp")
	b = be.AppendUint32(b, uint32(len(order)))
	dataAt := len(b) + 12*len(order)
	var data []byte
	for _, sig := range order {
		b = append(b, sig...)
		b = be.AppendUint32(b, uint32(dataAt+len(data)))
		b = be.AppendUint32(b, uint32(len(tags[sig])))
		data = append(data, tags[sig]...)
	}
	b = append(b, data...)
	be.PutUint32(b, uint32(len(b)))
	return b
}

func descV2(s string) []byte {
	t := append([]byte("desc\x00\x00\x00\x00"), binary.BigEndian.AppendUint32(nil, uint32(len(s)+1))...)
	return append(append(t, s...), 0)
}

// mlucV4 writes records (lang, country, text) as UTF-16BE.
func mlucV4(recs ...[3]string) []byte {
	be := binary.BigEndian
	t := append([]byte("mluc\x00\x00\x00\x00"), be.AppendUint32(be.AppendUint32(nil, uint32(len(recs))), 12)...)
	off := 16 + 12*len(recs)
	var strs []byte
	for _, r := range recs {
		var u []byte
		for _, c := range r[2] {
			u = be.AppendUint16(u, uint16(c))
		}
		t = append(t, r[0]+r[1]...)
		t = be.AppendUint32(be.AppendUint32(t, uint32(len(u))), uint32(off+len(strs)))
		strs = append(strs, u...)
	}
	return append(t, strs...)
}

func TestParseV2DescAndTextCopyright(t *testing.T) {
	b := build(map[string][]byte{
		"desc": descV2("Adobe RGB (1998)"),
		"cprt": []byte("text\x00\x00\x00\x00Copyright 2000 Adobe Systems Incorporated\x00"),
	}, "desc", "cprt")
	p, ok := Parse(b)
	want := Profile{Size: len(b), Description: "Adobe RGB (1998)", Copyright: "Copyright 2000 Adobe Systems Incorporated"}
	if !ok || p != want {
		t.Fatalf("Parse = %+v, %v; want %+v", p, ok, want)
	}
}

func TestParseV4MlucPrefersEnglish(t *testing.T) {
	b := build(map[string][]byte{
		"desc": mlucV4([3]string{"de", "DE", "Anzeige"}, [3]string{"en", "US", "Display P3"}),
		"cprt": mlucV4([3]string{"fr", "FR", "Droits"}),
	}, "cprt", "desc")
	p, ok := Parse(b)
	if !ok || p.Description != "Display P3" || p.Copyright != "Droits" {
		t.Fatalf("Parse = %+v, %v", p, ok)
	}
}

func TestParseTruncatedTagLeavesFieldBlank(t *testing.T) {
	b := build(map[string][]byte{"desc": descV2("Adobe RGB (1998)"), "cprt": []byte("text\x00\x00\x00\x00(c) 1998")}, "desc", "cprt")
	binary.BigEndian.PutUint32(b[128+4+8:], 1<<20) // desc size runs past the end
	p, ok := Parse(b)
	if !ok || p.Description != "" || p.Copyright != "(c) 1998" {
		t.Fatalf("Parse = %+v, %v", p, ok)
	}
}

func TestParseRejectsNonProfiles(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("short"), make([]byte, 200)} {
		if p, ok := Parse(b); ok {
			t.Errorf("Parse(%d bytes) = %+v, true", len(b), p)
		}
	}
}
