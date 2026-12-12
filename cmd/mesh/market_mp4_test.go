package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestVideoTrialDeliveryProfile(t *testing.T) {
	sample := filepath.Join("..", "..", "docs", "evidence", "wan-resume", "resumed.mp4")
	if err := checkTrialMP4(sample); err != nil {
		t.Fatal("built-in Wan sample:", err)
	}
	clip, err := os.ReadFile(sample)
	if err != nil {
		t.Fatal(err)
	}
	changeBox := func(data []byte, name string, payloadIndex int) []byte {
		t.Helper()
		at := bytes.Index(data, []byte(name))
		if at < 4 {
			t.Fatalf("missing fixture box %q", name)
		}
		data[at+4+payloadIndex] ^= 1
		return data
	}
	for name, edit := range map[string]func([]byte) []byte{
		"missing media bytes":    func(b []byte) []byte { return b[:len(b)-1] },
		"trailing bytes":         func(b []byte) []byte { return append(b, 0) },
		"unknown container":      func(b []byte) []byte { b[4] = 'x'; return b },
		"nonlocal reference":     func(b []byte) []byte { return changeBox(b, "url ", 3) },
		"wrong coded dimensions": func(b []byte) []byte { return changeBox(b, "avcC", 14) },
		"incorrect chunk offset": func(b []byte) []byte { return changeBox(b, "stco", 11) },
		"invalid sample span":    func(b []byte) []byte { return changeBox(b, "stsz", 15) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "video.mp4")
			if err := os.WriteFile(path, edit(bytes.Clone(clip)), 0600); err != nil {
				t.Fatal(err)
			}
			if checkTrialMP4(path) == nil {
				t.Fatal("invalid delivery accepted")
			}
		})
	}
}

// The isolated runner can supply its freshly encoded clip during acceptance.
// Keep the encoder's real output outside the source tree.
func TestVideoTrialIsolatedEncoderOutput(t *testing.T) {
	path := os.Getenv("MESH_TEST_PYAV_VIDEO")
	if path == "" {
		t.Skip("set MESH_TEST_PYAV_VIDEO to the isolated encoder output")
	}
	if err := checkTrialMP4(path); err != nil {
		t.Fatal("isolated PyAV delivery:", err)
	}
}
