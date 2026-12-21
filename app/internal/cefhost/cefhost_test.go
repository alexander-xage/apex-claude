package cefhost

import (
	"math"
	"testing"
)

func TestZoomScaleToLevel(t *testing.T) {
	tests := []struct {
		scale float64
		want  float64
	}{
		{0, 0},
		{-1, 0},
		{math.NaN(), 0},
		{math.Inf(1), 0},
		{1.0, 0},
		{1.2, 1.0},
		{1.44, 2.0},
		{1.0 / 1.2, -1.0},
	}
	for _, tc := range tests {
		got := ZoomScaleToLevel(tc.scale)
		if math.Abs(got-tc.want) > 1e-6 {
			t.Errorf("ZoomScaleToLevel(%v) = %v, want %v", tc.scale, got, tc.want)
		}
	}
}

func TestStubHostSafeDefaults(t *testing.T) {
	if IsAvailable() {
		t.Skip("running with -tags cef; skipping stub-only check")
	}
	h := New(Callbacks{})
	if err := h.Run(Config{}); err == nil {
		t.Fatal("expected stub Run to return error")
	}
	if err := h.OpenWindow("w1", "t", "http://127.0.0.1:1", Rect{Width: 800, Height: 600}, 400, 300, false); err == nil {
		t.Fatal("expected stub OpenWindow to return error")
	}
	if got := h.GetDisplays(); len(got) != 0 {
		t.Fatalf("expected nil displays on stub, got %v", got)
	}
	if err := h.SyncEmbeddedBounds("tab1", "main", 0, 0, 100, 100, true); err == nil {
		t.Fatal("expected stub SyncEmbeddedBounds to return error")
	}
	h.SetAllZoom(1.2)
	h.Quit()
}
