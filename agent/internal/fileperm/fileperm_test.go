package fileperm

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestrictOwnerOnlyAndRename(t *testing.T) {
	dir := t.TempDir()
	tmp, err := os.CreateTemp(dir, "secret-*.tmp")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := RestrictOwnerOnly(tmp); err != nil {
		_ = tmp.Close()
		t.Fatalf("RestrictOwnerOnly: %v", err)
	}
	if _, err := tmp.WriteString("sensitive-token-fixture\n"); err != nil {
		_ = tmp.Close()
		t.Fatalf("WriteString: %v", err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := VerifyOwnerOnly(tmpName); err != nil {
		t.Fatalf("VerifyOwnerOnly on temp file failed: %v", err)
	}

	finalPath := filepath.Join(dir, "secret.yaml")
	if err := os.Rename(tmpName, finalPath); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := VerifyOwnerOnly(finalPath); err != nil {
		t.Fatalf("VerifyOwnerOnly after rename failed: %v", err)
	}
}
