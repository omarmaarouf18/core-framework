package storage

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hexKey(b byte) string { return hex.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func put(t *testing.T, s *LocalStorage, key, content string) {
	t.Helper()
	if err := s.Upload(context.Background(), key, strings.NewReader(content), "text/plain"); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, s *LocalStorage, key string) (string, error) {
	t.Helper()
	rc, err := s.OpenFile(key)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b), nil
}

const (
	keyA = "a3eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	keyB = "b3eebc99-9c0b-4ef8-bb6d-6bb9bd380a22"
)

// The full rotation path: single key (v1 files) -> keyring with the old key
// kept for v1 -> re-encrypt -> old key dropped.
func TestKeyRotation(t *testing.T) {
	dir := t.TempDir()
	old, err := NewLocalStorage(dir, hexKey(0x11), "production")
	if err != nil {
		t.Fatal(err)
	}
	put(t, old, keyA, "written with the original single key")
	_ = old.Close()

	// Step 1: new key first (with an id), the old one kept for v1 files.
	ring, err := NewLocalStorage(dir, "k2:"+hexKey(0x22)+","+hexKey(0x11), "production")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := read(t, ring, keyA); err != nil || got != "written with the original single key" {
		t.Fatalf("v1 file under the keyring: %q, %v", got, err)
	}
	put(t, ring, keyB, "written with k2")
	raw, _ := os.ReadFile(filepath.Join(dir, keyB))
	if raw[0] != formatV2 || string(raw[2:2+raw[1]]) != "k2" {
		t.Fatalf("new file header = %v, want v2 with kid k2", raw[:4])
	}
	if n, err := ring.Size(keyB); err != nil || n != int64(len("written with k2")) {
		t.Fatalf("Size(v2) = %d, %v", n, err)
	}
	if n, err := ring.Size(keyA); err != nil || n != int64(len("written with the original single key")) {
		t.Fatalf("Size(v1) = %d, %v", n, err)
	}

	// Step 2: re-encrypt the old file with the active key.
	if err := ring.Reencrypt(context.Background(), keyA); err != nil {
		t.Fatal(err)
	}
	_ = ring.Close()

	// Step 3: the old key is gone; everything still reads.
	only, err := NewLocalStorage(dir, "k2:"+hexKey(0x22), "production")
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{keyA: "written with the original single key", keyB: "written with k2"} {
		if got, err := read(t, only, k); err != nil || got != want {
			t.Fatalf("%s after rotation: %q, %v", k, got, err)
		}
	}
}

func TestKeyringRefusesWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	a, _ := NewLocalStorage(dir, "k1:"+hexKey(0x01), "production")
	put(t, a, keyA, "x")
	b, _ := NewLocalStorage(dir, "k2:"+hexKey(0x02), "production")
	if _, err := read(t, b, keyA); err == nil || !strings.Contains(err.Error(), `key "k1"`) {
		t.Fatalf("a file of a dropped key: %v", err)
	}
	// Relabelling a file with another key id breaks authentication.
	raw, _ := os.ReadFile(filepath.Join(dir, keyA))
	raw[3] = '2' // "k1" -> "k2"
	_ = os.WriteFile(filepath.Join(dir, keyA), raw, 0o600)
	both, _ := NewLocalStorage(dir, "k2:"+hexKey(0x02)+",k1:"+hexKey(0x01), "production")
	if _, err := read(t, both, keyA); err == nil {
		t.Fatal("a relabelled file decrypted")
	}
}

func TestKeyringParsing(t *testing.T) {
	for _, bad := range []string{
		"zz",                              // not hex
		hexKey(0x01)[:10],                 // short
		hexKey(0x01) + "," + hexKey(0x02), // two keys without ids
		"k1:" + hexKey(0x01) + ",k1:" + hexKey(0x02), // duplicate id
		hexKey(0x01) + ",k1:" + hexKey(0x02),         // the encrypting key needs an id
	} {
		if _, err := parseKeyring(bad, "production"); err == nil {
			t.Errorf("parseKeyring(%.20q...) accepted", bad)
		} else if strings.Contains(err.Error(), hexKey(0x01)[:16]) {
			t.Errorf("error leaks key material: %v", err)
		}
	}
	if _, err := parseKeyring("", "production"); err == nil {
		t.Error("an empty key outside dev was accepted")
	}
}
