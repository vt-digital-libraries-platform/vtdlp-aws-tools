// Package iiif holds the pure, libvips-free parts of the tiler: path
// derivation, tile planning, derivative sizing, URI escaping and info.json
// rendering. Behaviour follows docs/ruby-reference.md.
package iiif

import (
	"fmt"
	"strconv"
	"strings"
)

// ItemPaths is where one item's output goes, derived from the job config the
// same way create_iiif_s3.rb derives it.
type ItemPaths struct {
	// Prefix is P: "/" + DEST_PREFIX + "/" + the input folder minus its last
	// two segments, e.g. "/federated/Ms1990_025/Box1/F2".
	Prefix string
	// ItemID is I: the folder above Access, e.g. "item7".
	ItemID string
}

// ImageBase is page n's image base path under the output root,
// P/tiles/I-n: unescaped, it is the image and service URI path in the
// manifest; escaped, the info.json @id path (D15).
func (p ItemPaths) ImageBase(n int) string {
	return p.Prefix + "/tiles/" + p.ItemID + "-" + strconv.Itoa(n)
}

// DerivePaths ports the prefix and item-id logic of create_iiif_s3.rb
// (ruby-reference.md §0). accessDir is cut from the first occurrence of
// collectionID onward; trailing slashes make no difference.
func DerivePaths(collectionID, accessDir, destPrefix string) (ItemPaths, error) {
	idx := strings.Index(accessDir, collectionID)
	if collectionID == "" || idx < 0 {
		return ItemPaths{}, fmt.Errorf("COLLECTION_IDENTIFIER %q does not occur in ACCESS_DIR %q", collectionID, accessDir)
	}
	segs := rubySplit(accessDir[idx:], "/")
	if len(segs) < 2 {
		return ItemPaths{}, fmt.Errorf("ACCESS_DIR %q needs at least two segments from %q onward (item folder and Access folder)", accessDir, collectionID)
	}
	prefix := destPrefix + "/" + strings.Join(segs[:len(segs)-2], "/")
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	return ItemPaths{Prefix: prefix, ItemID: segs[len(segs)-2]}, nil
}

// rubySplit mimics Ruby's String#split with a string separator: trailing
// empty fields are dropped, inner and leading ones are kept.
func rubySplit(s, sep string) []string {
	parts := strings.Split(s, sep)
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
