package updater

import (
	"crypto/ed25519"
	"encoding/base64"
)

// releasePublicKeyB64 is the base64 Ed25519 public key that signs SHA256SUMS.txt for every release.
// Rotation and recovery steps: docs/RELEASE.md. Private key lives only in the protected
// "release" GitHub environment secret RELEASE_SIGNING_KEY.
const releasePublicKeyB64 = "+QPLKbhRD+Nxp8GHVjwAdk/tkNJ2z7aNVnmF/sqlPLk="

func embeddedReleasePublicKey() ed25519.PublicKey {
	raw, err := base64.StdEncoding.DecodeString(releasePublicKeyB64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(raw)
}
