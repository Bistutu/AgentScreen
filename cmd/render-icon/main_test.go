package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestRenderIconAndICNS(t *testing.T) {
	master := renderIcon(iconSide)
	if master.Bounds().Dx() != 1024 || master.Bounds().Dy() != 1024 {
		t.Fatalf("unexpected dimensions: %v", master.Bounds())
	}
	// Corners outside the squircle should be transparent.
	if alpha := master.NRGBAAt(0, 0).A; alpha != 0 {
		t.Fatalf("expected transparent top-left corner, got alpha=%d", alpha)
	}
	// Center of optical cobalt screen should be opaque and blue-dominant.
	c := master.NRGBAAt(592, 586)
	if c.A != 255 || c.B <= c.R || c.B <= c.G {
		t.Fatalf("expected opaque optical cobalt screen pixel, got %+v", c)
	}

	icns, err := buildICNS(master)
	if err != nil {
		t.Fatalf("buildICNS: %v", err)
	}
	if string(icns[:4]) != "icns" {
		t.Fatalf("bad icns magic: %q", string(icns[:4]))
	}
	total := int(binary.BigEndian.Uint32(icns[4:8]))
	if total != len(icns) {
		t.Fatalf("icns length mismatch: header=%d actual=%d", total, len(icns))
	}

	off := 8
	var seen []string
	for off < len(icns) {
		kind := string(icns[off : off+4])
		size := int(binary.BigEndian.Uint32(icns[off+4 : off+8]))
		payload := icns[off+8 : off+size]
		cfg, err := png.DecodeConfig(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("chunk %s invalid PNG: %v", kind, err)
		}
		if cfg.Width != cfg.Height {
			t.Fatalf("chunk %s non-square: %dx%d", kind, cfg.Width, cfg.Height)
		}
		seen = append(seen, kind)
		off += size
	}
	if len(seen) != len(icnsEntries) {
		t.Fatalf("chunk count = %d, want %d (%v)", len(seen), len(icnsEntries), seen)
	}
	for i, want := range icnsEntries {
		if seen[i] != want.kind {
			t.Fatalf("chunk[%d] = %s, want %s", i, seen[i], want.kind)
		}
	}
}
