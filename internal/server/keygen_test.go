package server

import (
	"bytes"
	"encoding/base64"
	"testing"

	"golang.org/x/crypto/curve25519"
)

// TestGenerateWireGuardKeyPair verifies the v3 keygen contract: standard base64
// (44 chars with '=') of 32-byte X25519 keys, private key clamped per
// WireGuard rules, public key derivable from the private key, and every call
// yielding a fresh pair.
func TestGenerateWireGuardKeyPair(t *testing.T) {
	seenPriv := make(map[string]bool)
	seenPub := make(map[string]bool)
	for i := 0; i < 8; i++ {
		pair, err := GenerateWireGuardKeyPair()
		if err != nil {
			t.Fatalf("GenerateWireGuardKeyPair: %v", err)
		}
		for name, key := range map[string]string{"privateKey": pair.PrivateKey, "publicKey": pair.PublicKey} {
			if len(key) != 44 || key[43] != '=' {
				t.Fatalf("%s must be 44-char standard base64 ending in '=': %q (len=%d)", name, key, len(key))
			}
			raw, err := base64.StdEncoding.DecodeString(key)
			if err != nil || len(raw) != 32 {
				t.Fatalf("%s is not base64 of 32 bytes: %q (err=%v, len=%d)", name, key, err, len(raw))
			}
			// The same key format accepted by the VPN public-key API.
			if canonical, ok := parseBase64Key32(key); !ok || canonical != key {
				t.Fatalf("%s should be a canonical key: %q", name, key)
			}
		}

		priv, _ := base64.StdEncoding.DecodeString(pair.PrivateKey)
		pub, _ := base64.StdEncoding.DecodeString(pair.PublicKey)
		// WireGuard clamp: key[0] &= 248; key[31] &= 127; key[31] |= 64.
		if priv[0]&7 != 0 {
			t.Fatalf("private key low bits not cleared: key[0]=%#x", priv[0])
		}
		if priv[31]&0x80 != 0 || priv[31]&0x40 == 0 {
			t.Fatalf("private key high bits not clamped: key[31]=%#x", priv[31])
		}
		// The public key must be X25519(privateKey, base point).
		derived, err := curve25519.X25519(priv, curve25519.Basepoint)
		if err != nil {
			t.Fatalf("curve25519.X25519: %v", err)
		}
		if !bytes.Equal(derived, pub) {
			t.Fatalf("public key is not derivable from the private key:\nprivate=%s\npublic=%s\nderived=%s",
				pair.PrivateKey, pair.PublicKey, base64.StdEncoding.EncodeToString(derived))
		}
		if seenPriv[pair.PrivateKey] || seenPub[pair.PublicKey] {
			t.Fatalf("GenerateWireGuardKeyPair returned a repeated key")
		}
		seenPriv[pair.PrivateKey] = true
		seenPub[pair.PublicKey] = true
	}
}

func TestClampWireGuardPrivateKey(t *testing.T) {
	// All-ones: low three bits of byte 0 cleared, top bit of byte 31 cleared,
	// bit 6 of byte 31 set; other bytes untouched.
	key := bytes.Repeat([]byte{0xff}, 32)
	ClampWireGuardPrivateKey(key)
	if key[0] != 0xf8 {
		t.Fatalf("key[0] after clamp: %#x, want 0xf8", key[0])
	}
	if key[31] != 0x7f {
		t.Fatalf("key[31] after clamp: %#x, want 0x7f", key[31])
	}
	for i := 1; i < 31; i++ {
		if key[i] != 0xff {
			t.Fatalf("clamp modified byte %d", i)
		}
	}
	// All-zero: byte 0 stays 0, byte 31 becomes 0x40.
	zero := make([]byte, 32)
	ClampWireGuardPrivateKey(zero)
	if zero[0] != 0 || zero[31] != 0x40 {
		t.Fatalf("zero key clamp: [0]=%#x [31]=%#x", zero[0], zero[31])
	}
	// X25519 clamps internally too, so clamped and unclamped forms of the same
	// scalar derive the same public key; a clamped key is unchanged by clamp.
	raw := bytes.Repeat([]byte{0xab}, 32)
	wantPub, err := curve25519.X25519(raw, curve25519.Basepoint)
	if err != nil {
		t.Fatalf("X25519(raw): %v", err)
	}
	clamped := append([]byte(nil), raw...)
	ClampWireGuardPrivateKey(clamped)
	again := append([]byte(nil), clamped...)
	ClampWireGuardPrivateKey(again)
	if !bytes.Equal(again, clamped) {
		t.Fatalf("clamp must be idempotent")
	}
	gotPub, err := curve25519.X25519(clamped, curve25519.Basepoint)
	if err != nil || !bytes.Equal(gotPub, wantPub) {
		t.Fatalf("clamped scalar must derive the same public key (err=%v)", err)
	}
}
