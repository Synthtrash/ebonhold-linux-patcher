package launcher

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const releaseSignatureDomain = "ebonhold-launcher-release-v1"

// releasePublicKeyB64 holds the base64-encoded Ed25519 public key used to verify
// official launcher release signatures before installing an automatic update.
// Generate a keypair with `go run ./cmd/sign-release keygen`, embed the public
// key here, and store the private key in the GitHub Actions `release`
// environment secret RELEASE_SIGNING_KEY (gated by required reviewers) and
// backed up in Infisical.
var releasePublicKeyB64 = "yyZBFlUyAfpuijzMTYHblDPKCaAx2/sGxTuZ5TYzj0A="

// EmbeddedReleasePublicKey returns the base64-encoded Ed25519 public key compiled
// into this build.
func EmbeddedReleasePublicKey() string {
	return strings.TrimSpace(releasePublicKeyB64)
}

// ReleaseSignatureConfigured reports whether this build has a valid embedded
// Ed25519 release public key for verifying automatic updates.
func ReleaseSignatureConfigured() bool {
	_, err := ParseReleasePublicKey(releasePublicKeyB64)
	return err == nil
}

// GenerateReleaseKeypair creates a new Ed25519 release signing keypair and
// returns base64-encoded public key and 32-byte private seed strings.
func GenerateReleaseKeypair() (pubB64, privB64 string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

// ParseReleasePublicKey decodes a base64-encoded Ed25519 public key.
func ParseReleasePublicKey(b64 string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(b64)
	if trimmed == "" {
		return nil, errors.New("release signing public key is not configured")
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("release signing public key is invalid")
	}
	return ed25519.PublicKey(raw), nil
}

// ParseReleasePrivateKey decodes a base64-encoded Ed25519 private key (either
// a 32-byte seed or a full 64-byte private key).
func ParseReleasePrivateKey(b64 string) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(b64)
	if trimmed == "" {
		return nil, errors.New("release signing private key is empty")
	}
	raw, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, errors.New("release signing private key is not valid base64")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, errors.New("release signing private key has invalid length")
	}
}

// ReleaseSigningPayload builds the canonical message signed for a release asset.
// Binding version, asset name, and SHA-256 prevents tag replay and asset swap attacks.
func ReleaseSigningPayload(version, assetName, sha256Hex string) ([]byte, error) {
	version = strings.TrimSpace(version)
	assetName = strings.TrimSpace(assetName)
	digest := strings.ToLower(strings.TrimSpace(sha256Hex))
	if version == "" || strings.ContainsAny(version, " \t\r\n") {
		return nil, errors.New("invalid release version for signature")
	}
	if assetName == "" || strings.ContainsAny(assetName, "/\\ \t\r\n") {
		return nil, errors.New("invalid release asset name for signature")
	}
	if len(digest) != 64 {
		return nil, errors.New("invalid release SHA-256 digest for signature")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, errors.New("invalid release SHA-256 digest for signature")
	}
	msg := fmt.Sprintf("%s\nversion=%s\nasset=%s\nsha256=%s\n", releaseSignatureDomain, version, assetName, digest)
	return []byte(msg), nil
}

// SignReleaseArchive computes the SHA-256 digest of archivePath and signs the
// canonical release payload with privKeyB64.
func SignReleaseArchive(privKeyB64, version, archivePath string) (sigB64, sha256Hex string, err error) {
	priv, err := ParseReleasePrivateKey(privKeyB64)
	if err != nil {
		return "", "", err
	}
	digest, err := hashFileSHA256(archivePath)
	if err != nil {
		return "", "", err
	}
	payload, err := ReleaseSigningPayload(version, filepath.Base(archivePath), digest)
	if err != nil {
		return "", "", err
	}
	sig := ed25519.Sign(priv, payload)
	return base64.StdEncoding.EncodeToString(sig), digest, nil
}

// VerifyReleaseSignature checks sigB64 against pubKey over the canonical release payload.
func VerifyReleaseSignature(pubKey ed25519.PublicKey, version, assetName, sha256Hex, sigB64 string) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return errors.New("release signing public key is invalid")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("release signature is malformed")
	}
	payload, err := ReleaseSigningPayload(version, assetName, sha256Hex)
	if err != nil {
		return err
	}
	if !ed25519.Verify(pubKey, payload, sig) {
		return errors.New("release signature verification failed")
	}
	return nil
}

// VerifyReleaseArchiveFile hashes archivePath and verifies the detached signature in sigPath.
func VerifyReleaseArchiveFile(pubKeyB64, version, archivePath, sigPath string) error {
	pubKey, err := ParseReleasePublicKey(pubKeyB64)
	if err != nil {
		return err
	}
	sigData, err := os.ReadFile(sigPath)
	if err != nil {
		return err
	}
	digest, err := hashFileSHA256(archivePath)
	if err != nil {
		return err
	}
	return VerifyReleaseSignature(pubKey, version, filepath.Base(archivePath), digest, string(sigData))
}

func hashFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
