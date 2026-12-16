package iiif

import (
	"slices"
	"testing"
)

func TestPlanDerivatives(t *testing.T) {
	cases := []struct {
		w, h int
		want []Derivative
	}{
		{4309, 2702, []Derivative{
			{Name: "full", Width: 4309, Height: 2702, Path: "full/full/0/default.jpg"},
			{Name: "thumbnail", Width: 250, Height: 157, Path: "full/250,/0/default.jpg"},
			{Name: "reference", Width: 600, Height: 376, Path: "full/600,/0/default.jpg"},
			{Name: "access", Width: 1200, Height: 752, Path: "full/1200,/0/default.jpg"},
		}},
		// Small images are upscaled, as in the gem.
		{300, 200, []Derivative{
			{Name: "full", Width: 300, Height: 200, Path: "full/full/0/default.jpg"},
			{Name: "thumbnail", Width: 250, Height: 167, Path: "full/250,/0/default.jpg"},
			{Name: "reference", Width: 600, Height: 400, Path: "full/600,/0/default.jpg"},
			{Name: "access", Width: 1200, Height: 800, Path: "full/1200,/0/default.jpg"},
		}},
		// Portrait, and a sliver whose short side would round to 0.
		{2000, 3000, []Derivative{
			{Name: "full", Width: 2000, Height: 3000, Path: "full/full/0/default.jpg"},
			{Name: "thumbnail", Width: 167, Height: 250, Path: "full/167,/0/default.jpg"},
			{Name: "reference", Width: 400, Height: 600, Path: "full/400,/0/default.jpg"},
			{Name: "access", Width: 800, Height: 1200, Path: "full/800,/0/default.jpg"},
		}},
		{5000, 1, []Derivative{
			{Name: "full", Width: 5000, Height: 1, Path: "full/full/0/default.jpg"},
			{Name: "thumbnail", Width: 250, Height: 1, Path: "full/250,/0/default.jpg"},
			{Name: "reference", Width: 600, Height: 1, Path: "full/600,/0/default.jpg"},
			{Name: "access", Width: 1200, Height: 1, Path: "full/1200,/0/default.jpg"},
		}},
	}
	for _, c := range cases {
		if got := PlanDerivatives(c.w, c.h); !slices.Equal(got, c.want) {
			t.Errorf("%dx%d:\n got %+v\nwant %+v", c.w, c.h, got, c.want)
		}
	}
}
