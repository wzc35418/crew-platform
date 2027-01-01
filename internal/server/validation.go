package server

import (
	"encoding/base64"
	"regexp"
	"strings"
)

// Validation patterns from docs/CONTRACT.md 2.3.
var (
	// usernameRe: [a-z0-9][a-z0-9._-]{2,31} (3..32 characters).
	usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,31}$`)
	// slugRe: [a-z0-9][a-z0-9-]{1,47} (2..48 characters).
	slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	// channelIDRe: [a-z0-9][a-z0-9_-]{1,31} (2..32 characters).
	channelIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)
	// sha256LowerRe matches exactly 64 lowercase hexadecimal characters.
	sha256LowerRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// sha256AnyRe matches exactly 64 hexadecimal characters in either case.
	sha256AnyRe = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// parseBase64Key32 accepts a 32-byte key as canonical standard base64 (44
// characters ending in '=') or as the unpadded standard base64 form (43
// characters), and returns the canonical padded encoding. It is shared by the
// WireGuard peer public keys and the Ed25519 login public keys.
//
// Surrounding whitespace is ignored; any other base64 alphabet (for example
// base64url) or a payload that does not decode to exactly 32 bytes is rejected.
func parseBase64Key32(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	var decoded []byte
	var err error
	switch len(s) {
	case 44:
		if s[43] != '=' {
			return "", false
		}
		decoded, err = base64.StdEncoding.DecodeString(s)
	case 43:
		decoded, err = base64.RawStdEncoding.DecodeString(s)
	default:
		return "", false
	}
	if err != nil || len(decoded) != 32 {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(decoded), true
}
