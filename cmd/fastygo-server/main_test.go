package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestRunMigrateCLISQLiteToSQLiteWithVerify(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.db")
	dstPath := filepath.Join(dir, "dst.db")

	src, err := sqlite.Open(ctx, srcPath)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	if err := src.SaveDataset(ctx, domain.Dataset{
		ID:                "site_cli",
		Name:              "Site CLI",
		EntityFingerprint: "3:abcdef1234567890",
	}); err != nil {
		t.Fatalf("SaveDataset: %v", err)
	}
	if _, err := src.CreateRecord(ctx, domain.Record{
		ID: "r1", DatasetID: "site_cli", Collection: "posts", Data: map[string]any{"title": "Hello"},
	}); err != nil {
		t.Fatalf("CreateRecord: %v", err)
	}
	if _, err := src.PutBlob(ctx, []byte("binary-asset")); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	_ = src.Close()

	var buf bytes.Buffer
	err = runMigrate(ctx, []string{
		"--from", "sqlite://" + srcPath,
		"--to", "sqlite://" + dstPath,
		"--verify",
	}, &buf)
	if err != nil {
		t.Fatalf("runMigrate: %v", err)
	}
	if !strings.Contains(buf.String(), "verified datasets=1 records=1 tombstones=0 blobs=1") {
		t.Fatalf("unexpected CLI output: %s", buf.String())
	}
}
