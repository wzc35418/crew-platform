package server

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"

	"golang.org/x/crypto/curve25519"
)

// WireGuardKeyPair is the JSON document printed by "crewserver keygen"
// (docs/CONTRACT.md 8.6). Both keys are standard base64 of 32 bytes
// (44 characters ending in '=').
type WireGuardKeyPair struct {
	PrivateKey string `json:"privateKey"`
	PublicKey  string `json:"publicKey"`
}

// ClampWireGuardPrivateKey applies the WireGuard (RFC 7748) clamping rules to a
// 32-byte X25519 private key in place: key[0] &= 248; key[31] &= 127;
// key[31] |= 64.
func ClampWireGuardPrivateKey(key []byte) {
	key[0] &= 248
	key[31] &= 127
	key[31] |= 64
}

// GenerateWireGuardKeyPair creates a fresh WireGuard X25519 key pair using only
// golang.org/x/crypto/curve25519 and crypto/rand. The private key is clamped
// per WireGuard rules before the public key is derived, so the printed private
// key is already canonical and matches what `wg` would use.
func GenerateWireGuardKeyPair() (WireGuardKeyPair, error) {
	var priv [32]byte
	if _, err := rand.Read(priv[:]); err != nil {
		return WireGuardKeyPair{}, fmt.Errorf("生成 WireGuard 私钥失败: %w", err)
	}
	ClampWireGuardPrivateKey(priv[:])
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		return WireGuardKeyPair{}, fmt.Errorf("推导 WireGuard 公钥失败: %w", err)
	}
	return WireGuardKeyPair{
		PrivateKey: base64.StdEncoding.EncodeToString(priv[:]),
		PublicKey:  base64.StdEncoding.EncodeToString(pub),
	}, nil
}
