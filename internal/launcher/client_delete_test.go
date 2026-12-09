package launcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteClientFolderValidatesAndRemovesIsolatedCopy(t *testing.T) {
	prod := makeTestClientFolder(t)
	ptr := makeTestClientFolder(t)
	writeTestFile(t, filepath.Join(ptr, "Data", "patch.MPQ"), "0123456789")

	size, err := ClientFolderSize(context.Background(), ptr, []string{prod})
	if err != nil {
		t.Fatalf("ClientFolderSize failed: %v", err)
	}
	if size < 13 { // "exe" (3) + "0123456789" (10)
		t.Fatalf("ClientFolderSize = %d, want >= 13", size)
	}

	freed, err := DeleteClientFolder(context.Background(), ptr, []string{prod})
	if err != nil {
		t.Fatalf("DeleteClientFolder failed: %v", err)
	}
	if freed != size {
		t.Fatalf("freed = %d, want %d", freed, size)
	}
	if _, err := os.Lstat(ptr); !os.IsNotExist(err) {
		t.Fatalf("PTR folder still exists after deletion: %v", err)
	}
	if _, err := os.Stat(filepath.Join(prod, "Wow.exe")); err != nil {
		t.Fatalf("protected Production folder was affected: %v", err)
	}
}

func TestDeleteClientFolderRefusesUnsafeTargets(t *testing.T) {
	prod := makeTestClientFolder(t)

	// Overlapping / identical protected folder must be refused.
	if _, err := DeleteClientFolder(context.Background(), prod, []string{prod}); err == nil {
		t.Fatal("accepted deleting protected folder")
	}

	// Symlinked folder must be refused without deleting its target.
	link := filepath.Join(t.TempDir(), "ptr-link")
	if err := os.Symlink(prod, link); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteClientFolder(context.Background(), link, nil); err == nil {
		t.Fatal("accepted deleting symlinked folder")
	}
	if _, err := os.Stat(filepath.Join(prod, "Wow.exe")); err != nil {
		t.Fatal("symlink target was damaged")
	}

	// Non-WoW folder (missing Wow.exe / Data) must be refused.
	nonWow := t.TempDir()
	writeTestFile(t, filepath.Join(nonWow, "notes.txt"), "keep me")
	if _, err := DeleteClientFolder(context.Background(), nonWow, nil); err == nil {
		t.Fatal("accepted deleting non-client folder")
	}
	if _, err := os.Stat(filepath.Join(nonWow, "notes.txt")); err != nil {
		t.Fatal("non-client folder was damaged")
	}
}
