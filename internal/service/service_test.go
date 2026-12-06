package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacyDataDirMovesLegacyFolder(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "cplane-manager")
	target := filepath.Join(root, "orchestra-node")

	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(legacy, "k3s-manager.db")
	if err := os.WriteFile(dbPath, []byte("legacy-db"), 0o600); err != nil {
		t.Fatal(err)
	}

	migrated, err := migrateLegacyDataDir(target, legacy)
	if err != nil {
		t.Fatalf("migrateLegacyDataDir: %v", err)
	}
	if !migrated {
		t.Fatal("expected migration to run")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy dir still exists: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(target, "k3s-manager.db"))
	if err != nil || string(got) != "legacy-db" {
		t.Fatalf("migrated file = %q (%v), want legacy-db", got, err)
	}
}

func TestMigrateLegacyDataDirKeepsNonEmptyTarget(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, "cplane-manager")
	target := filepath.Join(root, "orchestra-node")

	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "orchestra-node.db"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}

	migrated, err := migrateLegacyDataDir(target, legacy)
	if err != nil {
		t.Fatalf("migrateLegacyDataDir: %v", err)
	}
	if migrated {
		t.Fatal("expected non-empty target dir not to be overwritten")
	}
}
