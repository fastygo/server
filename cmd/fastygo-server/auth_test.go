package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthConfig(t *testing.T) {
	if _, err := authConfig("/api", true, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := authConfig("/api", false, "tok", "", ""); err == nil {
		t.Fatal("online mode without grants must fail")
	}
	if _, err := authConfig("/api", false, "tok", "nope", ""); err == nil {
		t.Fatal("invalid grants must fail")
	}
	if _, err := authConfig("/api", false, "tok", `[{"dataset":"a","role":"root"}]`, ""); err == nil {
		t.Fatal("unknown role must fail")
	}
	cfg, err := authConfig("/api", false, "tok", `[{"dataset":"a","role":"read"}]`, "")
	if err != nil || len(cfg.BearerGrants) != 1 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`[{"token":"t","id":"u","grants":[{"dataset":"*","role":"admin"}]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = authConfig("/api", false, "", "", path)
	if err != nil || len(cfg.Credentials) != 1 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	if _, err := authConfig("/api", false, "", "", path+".missing"); err == nil {
		t.Fatal("missing file must fail")
	}
}
