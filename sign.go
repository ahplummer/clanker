package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// Signer signs answers with the owner's Ed25519 key.
type Signer struct {
	key ed25519.PrivateKey
	kid string
}

// newSigner reads a base64 Ed25519 seed as printed by "clanker keygen".
func newSigner(seed string) (*Signer, error) {
	raw, err := base64.StdEncoding.DecodeString(seed)
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, fmt.Errorf("SIGNING_KEY must be %d bytes in base64; run \"clanker keygen\" to make one", ed25519.SeedSize)
	}
	key := ed25519.NewKeyFromSeed(raw)
	sum := sha256.Sum256(key.Public().(ed25519.PublicKey))
	return &Signer{key: key, kid: "ed25519:" + hex.EncodeToString(sum[:8])}, nil
}

func generateSeed() string {
	seed := make([]byte, ed25519.SeedSize)
	rand.Read(seed)
	return base64.StdEncoding.EncodeToString(seed)
}

// sign returns the signature object that askmyclanker/0.1 recommends: it ships
// the exact string that was signed.
func (s *Signer) sign(payload string) map[string]any {
	return map[string]any{
		"algorithm": "Ed25519",
		"kid":       s.kid,
		"signature": base64.RawURLEncoding.EncodeToString(ed25519.Sign(s.key, []byte(payload))),
		"payload":   payload,
	}
}

func (s *Signer) keyDocument(issuer string) map[string]any {
	return map[string]any{
		"issuer":    issuer,
		"algorithm": "Ed25519",
		"kid":       s.kid,
		"publicKey": map[string]string{
			"kty": "OKP",
			"crv": "Ed25519",
			"x":   base64.RawURLEncoding.EncodeToString(s.key.Public().(ed25519.PublicKey)),
		},
	}
}
