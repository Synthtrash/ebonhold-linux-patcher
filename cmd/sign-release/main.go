package main

import (
	"crypto/ed25519"
	"fmt"
	"os"

	"github.com/synthtrash/ebonhold-linux-patcher/internal/launcher"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "sign-release: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	switch args[0] {
	case "keygen":
		if len(args) != 1 {
			return usageError()
		}
		pub, priv, err := launcher.GenerateReleaseKeypair()
		if err != nil {
			return err
		}
		fmt.Printf("PUBLIC_KEY=%s\n", pub)
		fmt.Printf("PRIVATE_KEY=%s\n", priv)
		fmt.Fprintln(os.Stderr, "Keep PRIVATE_KEY offline (for example ~/.config/ebonhold-release/signing.key with mode 0600, plus a password-manager backup).")
		fmt.Fprintln(os.Stderr, "Embed PUBLIC_KEY in internal/launcher/release_sig.go (releasePublicKeyB64).")
		return nil

	case "pubkey":
		if len(args) != 1 {
			return usageError()
		}
		pub := launcher.EmbeddedReleasePublicKey()
		if _, err := launcher.ParseReleasePublicKey(pub); err != nil {
			return err
		}
		fmt.Println(pub)
		return nil

	case "sign":
		if len(args) != 3 {
			return usageError()
		}
		version, archivePath := args[1], args[2]
		privB64 := os.Getenv("RELEASE_SIGNING_KEY")
		if privB64 == "" {
			return fmt.Errorf("RELEASE_SIGNING_KEY environment variable is not set")
		}
		priv, err := launcher.ParseReleasePrivateKey(privB64)
		if err != nil {
			return err
		}
		sigB64, digest, err := launcher.SignReleaseArchive(privB64, version, archivePath)
		if err != nil {
			return err
		}
		sigPath := archivePath + ".sig"
		if err := os.WriteFile(sigPath, []byte(sigB64+"\n"), 0644); err != nil {
			return err
		}
		// Immediately self-verify the written signature against the derived public key.
		pub := priv.Public().(ed25519.PublicKey)
		if err := launcher.VerifyReleaseSignature(pub, version, archiveBase(archivePath), digest, sigB64); err != nil {
			_ = os.Remove(sigPath)
			return fmt.Errorf("self-check failed: %w", err)
		}
		return nil

	case "verify":
		if len(args) != 5 {
			return usageError()
		}
		pubB64, version, archivePath, sigPath := args[1], args[2], args[3], args[4]
		if err := launcher.VerifyReleaseArchiveFile(pubB64, version, archivePath, sigPath); err != nil {
			return err
		}
		return nil

	default:
		return usageError()
	}
}

func archiveBase(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[i+1:]
		}
	}
	return path
}

func usageError() error {
	return fmt.Errorf("usage:\n  sign-release keygen\n  sign-release pubkey\n  RELEASE_SIGNING_KEY=... sign-release sign <version> <archive-path>\n  sign-release verify <pubkey-b64> <version> <archive-path> <sig-path>")
}
