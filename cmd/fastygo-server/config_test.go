package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestMainProcessHelper(t *testing.T) {
	if os.Getenv("FASTYGO_TEST_MAIN_PROCESS") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"fastygo-server"}, os.Args[i+1:]...)
			break
		}
	}
	main()
	os.Exit(0)
}

func runConfigProcess(t *testing.T, args []string, env ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmdArgs := append([]string{"-test.run=^TestMainProcessHelper$", "--"}, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
	cmd.Env = append(os.Environ(), "FASTYGO_TEST_MAIN_PROCESS=1", "FASTYGO_SERVER_WEBHOOK_URL=", "FASTYGO_SERVER_BEARER_TOKEN=", "FASTYGO_SERVER_BEARER_GRANTS=", "FASTYGO_SERVER_CREDENTIALS=")
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("process did not exit for %v; stderr: %s", args, stderr.String())
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("process for %v: %v, want non-zero exit; stderr: %s", args, err, stderr.String())
	}
	return exitErr.ExitCode(), stdout.String(), stderr.String()
}

func TestInvalidConfigurationExits(t *testing.T) {
	db := filepath.Join(t.TempDir(), "server.db")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-max-request-bytes=-1"}, "MaxRequestBytes must not be negative"},
		{[]string{"-max-snapshot-bytes=-1"}, "MaxSnapshotBytes must not be negative"},
		{[]string{"-max-snapshot-imports=-1"}, "MaxSnapshotImports must not be negative"},
		{[]string{"-max-request-bytes=abc"}, "invalid value"},
		{[]string{"-max-snapshot-bytes=999999999999999999999"}, "invalid value"},
		{[]string{"-max-snapshot-imports=abc"}, "invalid value"},
		{[]string{"-unknown-limit=1"}, "flag provided but not defined"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			args := append([]string{"-listen", "127.0.0.1:0", "-dsn", "sqlite://" + db}, tc.args...)
			code, _, stderr := runConfigProcess(t, args)
			if code == 0 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit %d, stderr %q, want %q", code, stderr, tc.want)
			}
			if strings.HasPrefix(tc.want, "Max") && !strings.Contains(stderr, "invalid server configuration") {
				t.Fatalf("stderr lacks configuration message: %q", stderr)
			}
		})
	}
	if _, err := os.Stat(db); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid limits opened the database: %v", err)
	}

	code, _, stderr := runConfigProcess(t, []string{"-listen", "127.0.0.1:0", "-dsn", "memory://", "-offline=false"}, fmt.Sprintf("FASTYGO_SERVER_CREDENTIALS=%s", filepath.Join(t.TempDir(), "missing.json")))
	if code == 0 || !strings.Contains(stderr, "auth config") {
		t.Fatalf("invalid auth config: exit %d, stderr %q", code, stderr)
	}
}

func TestNewHTTPHandlerRejectsInvalidConfig(t *testing.T) {
	st := memory.NewStore()
	svc := service.NewCoreService(st, st, st, st, st)
	h, err := newHTTPHandler(svc, httpapi.Config{MaxRequestBytes: -1})
	if err == nil || h != nil {
		t.Fatalf("handler %v, error %v", h, err)
	}
	h, err = newHTTPHandler(svc, httpapi.Config{OfflineMode: true, MaxSnapshotImports: 2})
	if err != nil || h == nil {
		t.Fatalf("valid handler %v, error %v", h, err)
	}
}
