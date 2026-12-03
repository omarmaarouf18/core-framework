package storage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
)

// File formats. v1 (single key): [1][nonce][ciphertext+tag], AAD = [1]+key.
// v2 (keyring): [2][len(kid)][kid][nonce][ciphertext+tag], AAD = the header
// before the nonce + key, so a file cannot be relabelled with another kid.
const (
	formatV1 byte = 1
	formatV2 byte = 2
)

// keyring holds the AES-256-GCM keys: active encrypts new files, every key
// decrypts the files written with it. legacy decrypts v1 files.
type keyring struct {
	active string // "" in single-key mode: new files are written as v1
	keys   map[string]cipher.AEAD
	legacy cipher.AEAD
}

// parseKeyring reads DOCUMENT_ENCRYPTION_KEY:
//
//	"<64 hex>"                  one key, v1 files (the original format)
//	"k2:<64 hex>,k1:<64 hex>"   a keyring: k2 encrypts, both decrypt (v2)
//	"k2:<64 hex>,<64 hex>"      a keyring plus the key of existing v1 files
//
// In dev an empty value means a random key for the process.
func parseKeyring(spec, appEnv string) (*keyring, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		if appEnv != "local" && appEnv != "test" {
			return nil, fmt.Errorf("storage: DOCUMENT_ENCRYPTION_KEY is required in environment: %q", appEnv)
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("storage: failed to generate ephemeral random key: %w", err)
		}
		log.Printf("WARNING: storage: DOCUMENT_ENCRYPTION_KEY not set; using ephemeral random key for %s", appEnv)
		a, err := newAEAD(key)
		if err != nil {
			return nil, err
		}
		return &keyring{keys: map[string]cipher.AEAD{}, legacy: a}, nil
	}
	r := &keyring{keys: map[string]cipher.AEAD{}}
	for i, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		kid, hexKey, hasID := strings.Cut(item, ":")
		if !hasID {
			kid, hexKey = "", item
		}
		raw, err := hex.DecodeString(hexKey)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("storage: DOCUMENT_ENCRYPTION_KEY item %d must be 64 hex characters (32 bytes)", i+1)
		}
		a, err := newAEAD(raw)
		if err != nil {
			return nil, err
		}
		if !hasID {
			if r.legacy != nil {
				return nil, errors.New("storage: DOCUMENT_ENCRYPTION_KEY holds two keys without an id")
			}
			r.legacy = a
			continue
		}
		if kid == "" || len(kid) > 32 || strings.ContainsAny(kid, " \t") {
			return nil, fmt.Errorf("storage: DOCUMENT_ENCRYPTION_KEY item %d: key id must be 1-32 characters", i+1)
		}
		if _, dup := r.keys[kid]; dup {
			return nil, fmt.Errorf("storage: DOCUMENT_ENCRYPTION_KEY: key id %s appears twice", kid)
		}
		if r.active == "" {
			r.active = kid
		}
		r.keys[kid] = a
	}
	if r.active != "" && r.legacy != nil && !strings.Contains(strings.SplitN(spec, ",", 2)[0], ":") {
		return nil, errors.New("storage: DOCUMENT_ENCRYPTION_KEY: the first key encrypts and needs an id when ids are used")
	}
	return r, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("storage: new cipher: %w", err)
	}
	return cipher.NewGCM(block)
}

// writeHeader is the header for a new file (without the nonce) and the AEAD
// that seals it.
func (r *keyring) writeHeader() ([]byte, cipher.AEAD) {
	if r.active == "" {
		return []byte{formatV1}, r.legacy
	}
	h := append([]byte{formatV2, byte(len(r.active))}, r.active...) // #nosec G115 -- key ids are at most 32 bytes (parseKeyring)
	return h, r.keys[r.active]
}

// readHeader parses data's header: it returns the header before the nonce
// (part of the AAD), the AEAD to open it and the header length with nonce.
func (r *keyring) readHeader(data []byte) (prefix []byte, a cipher.AEAD, size int, err error) {
	if len(data) < 1+12 { // the shortest header: version + a 12-byte nonce
		return nil, nil, 0, errors.New("file is too short to contain a valid header")
	}
	switch data[0] {
	case formatV1:
		if r.legacy == nil {
			return nil, nil, 0, errors.New("a v1 file and no key without an id (add the old key to DOCUMENT_ENCRYPTION_KEY)")
		}
		prefix, a = data[:1], r.legacy
	case formatV2:
		if len(data) < 2 || len(data) < 2+int(data[1]) {
			return nil, nil, 0, errors.New("truncated header")
		}
		prefix = data[:2+int(data[1])]
		kid := string(prefix[2:])
		a = r.keys[kid]
		if a == nil {
			return nil, nil, 0, fmt.Errorf("encrypted with key %q, which DOCUMENT_ENCRYPTION_KEY no longer holds", kid)
		}
	default:
		return nil, nil, 0, fmt.Errorf("unsupported file format version %d", data[0])
	}
	size = len(prefix) + a.NonceSize()
	if len(data) < size {
		return nil, nil, 0, errors.New("file is too short to contain a valid header")
	}
	return prefix, a, size, nil
}
