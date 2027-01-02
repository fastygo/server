package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/outbox"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/factory"
	"github.com/fastygo/server/pkg/store/migrate"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := runMigrate(context.Background(), os.Args[2:], os.Stdout); err != nil {
			log.Fatalf("migrate failed: %v", err)
		}
		return
	}

	listen := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	basePath := flag.String("base-path", "/api/v1", "REST API base path")
	dsn := flag.String("dsn", os.Getenv("FASTYGO_SERVER_DSN"), "Store DSN (memory://, sqlite://..., postgres://...)")
	offline := flag.Bool("offline", true, "Run in local single-user offline mode")
	credsFile := flag.String("credentials", os.Getenv("FASTYGO_SERVER_CREDENTIALS"), "JSON file with bearer credentials and dataset grants")
	webhook := flag.String("webhook", os.Getenv("FASTYGO_SERVER_WEBHOOK_URL"), "URL that receives queued jobs")
	topics := flag.String("webhook-topics", os.Getenv("FASTYGO_SERVER_WEBHOOK_TOPICS"), "Comma-separated job topics delivered to the webhook")
	syncMode := flag.String("sync-mode", string(domain.SyncCausal), "Snapshot import mode: causal or mirror")
	exports := flag.Int("max-snapshot-exports", 1, "Concurrent full snapshot exports; negative disables the limit")
	maxRequest := flag.Int64("max-request-bytes", 0, "Maximum REST and MCP request body size in bytes; zero uses 1 MiB")
	maxSnapshot := flag.Int64("max-snapshot-bytes", 0, "Maximum snapshot import size in bytes; zero uses 256 MiB")
	imports := flag.Int("max-snapshot-imports", 1, "Concurrent full and delta snapshot imports; zero uses 1")
	exportWait := flag.Duration("snapshot-export-wait", 0, "Maximum wait for a full snapshot export slot; zero uses 5s")
	bodyIdle := flag.Duration("request-body-idle-timeout", 0, "Maximum gap while reading a REST or MCP request body; zero uses 10s")
	bodyWindow := flag.Duration("request-body-window", 0, "Throughput window for REST and MCP request bodies; zero uses 20s")
	bodyMin := flag.Int64("request-body-min-bytes", 0, "Minimum REST and MCP request body bytes per throughput window; zero uses 128 KiB")
	importIdle := flag.Duration("snapshot-import-idle-timeout", 0, "Maximum gap while reading a snapshot import body; zero uses 30s")
	importWindow := flag.Duration("snapshot-import-window", 0, "Throughput window for snapshot import bodies; zero uses 40s")
	importMin := flag.Int64("snapshot-import-min-bytes", 0, "Minimum snapshot import body bytes per throughput window; zero uses 256 KiB")
	flag.Parse()
	bodyDeadlines := func(c *httpapi.Config) {
		c.RequestBodyIdleTimeout = *bodyIdle
		c.RequestBodyWindow = *bodyWindow
		c.RequestBodyMinBytes = *bodyMin
		c.SnapshotImportIdleTimeout = *importIdle
		c.SnapshotImportWindow = *importWindow
		c.SnapshotImportMinBytes = *importMin
	}
	limits := httpapi.Config{SnapshotExportWait: *exportWait, MaxSnapshotExports: *exports, MaxSnapshotImports: *imports, MaxRequestBytes: *maxRequest, MaxSnapshotBytes: *maxSnapshot}
	bodyDeadlines(&limits)
	if err := limits.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "invalid server configuration: %v\n", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := factory.Open(ctx, *dsn)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svc := service.NewCoreService(st, st, st, st, st)
	if err := svc.SetSyncMode(domain.SyncMode(*syncMode)); err != nil {
		log.Fatalf("sync mode: %v", err)
	}
	cfg, err := authConfig(*basePath, *offline, os.Getenv("FASTYGO_SERVER_BEARER_TOKEN"), os.Getenv("FASTYGO_SERVER_BEARER_GRANTS"), *credsFile)
	if err != nil {
		log.Fatalf("auth config: %v", err)
	}
	cfg.MaxSnapshotExports = *exports
	cfg.SnapshotExportWait = *exportWait
	cfg.MaxSnapshotImports = *imports
	cfg.MaxRequestBytes = *maxRequest
	cfg.MaxSnapshotBytes = *maxSnapshot
	bodyDeadlines(&cfg)
	h, err := newHTTPHandler(svc, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid server configuration: %v\n", err)
		os.Exit(2)
	}

	workerDone := make(chan struct{})
	worker, err := newWorker(st, *webhook, *topics, os.Getenv("FASTYGO_SERVER_WEBHOOK_SECRET"))
	if err != nil {
		log.Fatalf("worker config: %v", err)
	}
	go func() {
		defer close(workerDone)
		if worker != nil {
			worker.Run(ctx)
		}
	}()

	srv := &http.Server{
		Addr:              *listen,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ConnContext:       httpapi.ConnContext,
	}

	go func() {
		log.Printf("fastygo/server listening on %s (base=%s offline=%v)", *listen, *basePath, *offline)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	<-workerDone
}

func newHTTPHandler(svc *service.CoreService, cfg httpapi.Config) (*httpapi.Handler, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return httpapi.NewHandler(svc, cfg)
}

func newWorker(q ports.JobQueue, url, topics, secret string) (*outbox.Worker, error) {
	if url == "" {
		return nil, nil
	}
	d, err := outbox.NewDispatcher(q, outbox.Config{})
	if err != nil {
		return nil, err
	}
	h := outbox.Webhook(nil, url, []byte(secret))
	count := 0
	for _, t := range strings.Split(topics, ",") {
		if t = strings.TrimSpace(t); t != "" {
			d.Handle(t, h)
			count++
		}
	}
	if count == 0 {
		return nil, fmt.Errorf("webhook requires at least one topic")
	}
	return &outbox.Worker{Dispatcher: d, Concurrency: 2, OnError: func(err error) { log.Printf("worker: %v", err) }}, nil
}

func authConfig(basePath string, offline bool, token, grants, credsFile string) (httpapi.Config, error) {
	cfg := httpapi.Config{BasePath: basePath, BearerToken: token, OfflineMode: offline}
	if grants != "" {
		if err := json.Unmarshal([]byte(grants), &cfg.BearerGrants); err != nil {
			return cfg, fmt.Errorf("invalid FASTYGO_SERVER_BEARER_GRANTS")
		}
		if _, err := domain.NewScopedPrincipal("bearer", cfg.BearerGrants...); err != nil {
			return cfg, err
		}
	}
	if credsFile != "" {
		raw, err := os.ReadFile(credsFile)
		if err != nil {
			return cfg, err
		}
		if cfg.Credentials, err = httpapi.ParseCredentials(raw); err != nil {
			return cfg, err
		}
	}
	if !offline && len(cfg.Credentials) == 0 && (token == "" || len(cfg.BearerGrants) == 0) {
		return cfg, fmt.Errorf("online mode requires credentials or FASTYGO_SERVER_BEARER_TOKEN with FASTYGO_SERVER_BEARER_GRANTS")
	}
	return cfg, nil
}

func runMigrate(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fromDSN := fs.String("from", "", "Source store DSN")
	toDSN := fs.String("to", "", "Target store DSN")
	verify := fs.Bool("verify", true, "Verify source and target after migration")
	includeJobs := fs.Bool("include-jobs", false, "Transfer pending JobQueue entries")
	includeIdem := fs.Bool("include-idempotency", false, "Transfer idempotency keys")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *fromDSN == "" || *toDSN == "" {
		return fmt.Errorf("--from and --to DSNs are required")
	}

	src, err := factory.Open(ctx, *fromDSN)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	dst, err := factory.Open(ctx, *toDSN)
	if err != nil {
		return fmt.Errorf("open target: %w", err)
	}
	defer dst.Close()

	opts := migrate.Options{
		IncludeMedia:       true,
		IncludeIdempotency: *includeIdem,
		IncludeJobs:        *includeJobs,
	}
	rep, err := migrate.CopyAllWithOptions(ctx, src, dst, opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "migrated datasets=%d records=%d tombstones=%d blobs=%d idempotency=%d jobs=%d conflicts=%d\n",
		rep.Datasets, rep.Records, rep.Tombstones, rep.Blobs, rep.IdempotencyKeys, rep.Jobs, rep.Conflicts)

	if *verify {
		vrep, err := migrate.Verify(ctx, src, dst, opts)
		if err != nil {
			return fmt.Errorf("verify: %w", err)
		}
		fmt.Fprintf(out, "verified datasets=%d records=%d tombstones=%d blobs=%d idempotency=%d jobs=%d conflicts=%d\n",
			vrep.Datasets, vrep.Records, vrep.Tombstones, vrep.Blobs, vrep.IdempotencyKeys, vrep.Jobs, rep.Conflicts)
	}
	return nil
}
