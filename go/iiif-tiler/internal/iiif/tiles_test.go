package iiif

import (
	"maps"
	"slices"
	"testing"
)

func countByScale(tiles []Tile) map[int]int {
	m := map[int]int{}
	for _, t := range tiles {
		m[t.Scale]++
	}
	return m
}

func TestPlanTiles2400x1600(t *testing.T) {
	tiles := PlanTiles(2400, 1600)
	if got, want := countByScale(tiles), map[int]int{1: 20, 2: 6, 4: 2, 8: 1}; !maps.Equal(got, want) {
		t.Fatalf("tiles per scale = %v, want %v", got, want)
	}
	// Spot-check edge tiles and the full path list at the coarse scales.
	var coarse []string
	for _, tl := range tiles {
		if tl.Scale >= 4 {
			coarse = append(coarse, tl.Path())
		}
	}
	want := []string{
		"0,0,2048,1600/512,/0/default.jpg",
		"2048,0,352,1600/88,/0/default.jpg",
		"0,0,2400,1600/300,/0/default.jpg",
	}
	if !slices.Equal(coarse, want) {
		t.Errorf("coarse tile paths = %v, want %v", coarse, want)
	}
	if !slices.Contains(tiles, Tile{Scale: 1, X: 2048, Y: 1536, W: 352, H: 64, XSize: 352, YSize: 64}) {
		t.Error("missing s=1 bottom-right corner tile 2048,1536,352,64")
	}
	if !slices.Contains(tiles, Tile{Scale: 2, X: 2048, Y: 1024, W: 352, H: 576, XSize: 176, YSize: 288}) {
		t.Error("missing s=2 bottom-right corner tile 2048,1024,352,576 at 176x288")
	}
}

func TestPlanTiles4309x2702(t *testing.T) {
	tiles := PlanTiles(4309, 2702)
	if got, want := countByScale(tiles), map[int]int{1: 54, 2: 15, 4: 6, 8: 2}; !maps.Equal(got, want) {
		t.Fatalf("tiles per scale = %v, want %v", got, want)
	}
	for _, want := range []Tile{
		{Scale: 1, X: 4096, Y: 2560, W: 213, H: 142, XSize: 213, YSize: 142},
		{Scale: 2, X: 4096, Y: 2048, W: 213, H: 654, XSize: 107, YSize: 327},
		{Scale: 4, X: 4096, Y: 2048, W: 213, H: 654, XSize: 54, YSize: 164},
		{Scale: 8, X: 0, Y: 0, W: 4096, H: 2702, XSize: 512, YSize: 338},
		{Scale: 8, X: 4096, Y: 0, W: 213, H: 2702, XSize: 27, YSize: 338},
	} {
		if !slices.Contains(tiles, want) {
			t.Errorf("missing tile %+v", want)
		}
	}
}

func TestPlanTiles4096x4096HasNoZeroSizeTiles(t *testing.T) {
	tiles := PlanTiles(4096, 4096)
	if got, want := countByScale(tiles), map[int]int{1: 64, 2: 16, 4: 4, 8: 1}; !maps.Equal(got, want) {
		t.Fatalf("tiles per scale = %v, want %v", got, want)
	}
	for _, tl := range tiles {
		if tl.W == 0 || tl.H == 0 || tl.XSize == 0 || tl.YSize == 0 {
			t.Errorf("zero-size tile %+v", tl)
		}
	}
}

func TestPlanTilesSmallImages(t *testing.T) {
	cases := []struct {
		w, h int
		want []string
	}{
		{512, 512, []string{
			"0,0,512,512/512,/0/default.jpg",
			"0,0,512,512/256,/0/default.jpg",
			"0,0,512,512/128,/0/default.jpg",
			"0,0,512,512/64,/0/default.jpg",
		}},
		{300, 200, []string{
			"0,0,300,200/300,/0/default.jpg",
			"0,0,300,200/150,/0/default.jpg",
			"0,0,300,200/75,/0/default.jpg",
			"0,0,300,200/38,/0/default.jpg",
		}},
	}
	for _, c := range cases {
		var got []string
		for _, tl := range PlanTiles(c.w, c.h) {
			got = append(got, tl.Path())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%dx%d paths = %v, want %v", c.w, c.h, got, c.want)
		}
	}
	// 300x200 at s=8: ySize = ceil(200/8) = 25.
	if last := PlanTiles(300, 200)[3]; last.YSize != 25 {
		t.Errorf("300x200 s=8 ySize = %d, want 25", last.YSize)
	}
}
