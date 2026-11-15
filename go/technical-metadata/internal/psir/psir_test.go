package psir

import (
	"encoding/binary"
	"testing"
)

func resource(id uint16, name string, data []byte) []byte {
	be := binary.BigEndian
	b := be.AppendUint16([]byte("8BIM"), id)
	pascal := append([]byte{byte(len(name))}, name...)
	if len(pascal)%2 == 1 {
		pascal = append(pascal, 0)
	}
	b = be.AppendUint32(append(b, pascal...), uint32(len(data)))
	b = append(b, data...)
	if len(data)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func slices(version uint32, name string) []byte {
	be := binary.BigEndian
	b := append(be.AppendUint32(nil, version), make([]byte, 16)...)
	b = be.AppendUint32(b, uint32(len(name)))
	for _, c := range name {
		b = be.AppendUint16(b, uint16(c))
	}
	return append(b, 0, 0, 0, 1) // slice count follows
}

func TestSliceNameFromVersion6Slices(t *testing.T) {
	b := append(resource(1005, "", make([]byte, 16)), resource(1036, "thumb", []byte{1, 2, 3})...)
	b = append(b, resource(1050, "", slices(6, "lgpst002096001"))...)
	res := Parse(b)
	if len(res) != 3 || len(res[1036]) != 3 {
		t.Fatalf("Parse: %d resources, 1036 = %v", len(res), res[1036])
	}
	if got := SliceName(res); got != "lgpst002096001" {
		t.Errorf("SliceName = %q", got)
	}
}

func TestSliceNameBlankWhenAbsentOrUnreadable(t *testing.T) {
	cases := map[string][]byte{
		"no resources":       nil,
		"no slices resource": resource(1005, "", make([]byte, 16)),
		"version 7 slices":   resource(1050, "", slices(7, "x")),
		"truncated slices":   resource(1050, "", slices(6, "lgpst")[:26]),
	}
	for name, b := range cases {
		if got := SliceName(Parse(b)); got != "" {
			t.Errorf("%s: SliceName = %q", name, got)
		}
	}
}

func TestParseKeepsResourcesBeforeATruncatedOne(t *testing.T) {
	b := resource(1005, "", make([]byte, 16))
	bad := resource(1036, "", make([]byte, 8))
	b = append(b, bad[:len(bad)-4]...)
	res := Parse(b)
	if _, ok := res[1005]; !ok || len(res) != 1 {
		t.Errorf("Parse = %v", res)
	}
}
