package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCatalogctlExportGenTSAndVerify(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "catalog.json")
	tsPath := filepath.Join(dir, "catalog.gen.ts")

	if err := run([]string{"export", "-out", jsonPath}); err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if err := run([]string{"gen-ts", "-out", tsPath}); err != nil {
		t.Fatalf("gen-ts failed: %v", err)
	}
	if err := run([]string{"verify", "-check-json", jsonPath, "-check-ts", tsPath}); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// Drift detection must fail verify
	if err := os.WriteFile(tsPath, []byte("// drifted\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "-check-ts", tsPath}); err == nil {
		t.Fatalf("expected verify -check-ts to fail on drifted file")
	}
}
