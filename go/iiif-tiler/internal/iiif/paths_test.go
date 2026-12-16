package iiif

import "testing"

func TestDerivePaths(t *testing.T) {
	cases := []struct {
		name, coll, access, prefix string
		wantP, wantI               string
	}{
		{"flat item", "harnesscoll", "harnesscoll/item001/Access/", "federated", "/federated/harnesscoll", "item001"},
		{"nested item", "Ms1990_025", "Ms1990_025/Box1/F2/item7/Access/", "federated", "/federated/Ms1990_025/Box1/F2", "item7"},
		{"no trailing slash", "harnesscoll", "harnesscoll/item001/Access", "federated", "/federated/harnesscoll", "item001"},
		{"leading path before collection", "harnesscoll", "some/root/harnesscoll/item001/Access/", "federated", "/federated/harnesscoll", "item001"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := DerivePaths(c.coll, c.access, c.prefix)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Prefix != c.wantP || got.ItemID != c.wantI {
				t.Errorf("got P=%q I=%q, want P=%q I=%q", got.Prefix, got.ItemID, c.wantP, c.wantI)
			}
		})
	}
}

func TestDerivePathsErrors(t *testing.T) {
	if _, err := DerivePaths("missing", "harnesscoll/item001/Access/", "federated"); err == nil {
		t.Error("expected error when collection identifier is not in ACCESS_DIR")
	}
	if _, err := DerivePaths("harnesscoll", "harnesscoll/", "federated"); err == nil {
		t.Error("expected error when fewer than two segments remain")
	}
}
