package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSelectICOEntry(t *testing.T) {
	ico, err := os.ReadFile(filepath.Join("build", "windows", "icon.ico"))
	if err != nil {
		t.Fatalf("read icon.ico: %v", err)
	}

	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

	cases := []struct {
		target int
	}{
		{target: 16},
		{target: 24},
		{target: 32},
		{target: 48},
		{target: 256},
		{target: 512},
	}

	var prevLen int
	for _, tc := range cases {
		payload, err := selectICOEntry(ico, tc.target)
		if err != nil {
			t.Fatalf("selectICOEntry(%d) failed: %v", tc.target, err)
		}
		if !bytes.HasPrefix(payload, pngSig) {
			t.Fatalf("selectICOEntry(%d) payload does not start with PNG signature", tc.target)
		}
		if tc.target == 16 {
			prevLen = len(payload)
		}
	}

	// Verify 24 selects the 32x32 entry (same as 32) and differs from 16x16.
	p24, err := selectICOEntry(ico, 24)
	if err != nil {
		t.Fatalf("selectICOEntry(24): %v", err)
	}
	p32, err := selectICOEntry(ico, 32)
	if err != nil {
		t.Fatalf("selectICOEntry(32): %v", err)
	}
	if !bytes.Equal(p24, p32) {
		t.Fatalf("expected target 24 to pick 32px entry")
	}
	if len(p32) == prevLen {
		t.Fatalf("expected 32px entry to differ from 16px entry")
	}

	// Verify 512 falls back to largest entry (256x256).
	p256, err := selectICOEntry(ico, 256)
	if err != nil {
		t.Fatalf("selectICOEntry(256): %v", err)
	}
	p512, err := selectICOEntry(ico, 512)
	if err != nil {
		t.Fatalf("selectICOEntry(512): %v", err)
	}
	if !bytes.Equal(p512, p256) {
		t.Fatalf("expected target 512 to fall back to 256px entry")
	}
}

func TestSelectICOEntryErrors(t *testing.T) {
	if _, err := selectICOEntry(nil, 32); err == nil {
		t.Fatal("expected error for empty buffer")
	}
	if _, err := selectICOEntry([]byte{0, 0, 1, 0, 1, 0, 16, 16}, 32); err == nil {
		t.Fatal("expected error for truncated directory")
	}
	if _, err := selectICOEntry([]byte{0, 0, 2, 0, 1, 0}, 32); err == nil {
		t.Fatal("expected error for non-ICO type")
	}
}
