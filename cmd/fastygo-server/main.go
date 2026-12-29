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
	"syscall"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/httpapi"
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
	dsn := flag.String("dsn", os.Getenv("FASTYGO_SERVER_DSN"), "Store DSN (memory://, sqlite://..., postgres://..., mariadb://...)")
	offline := flag.Bool("offline", true, "Run in local single-user offline mode")
	credsFile := flag.String("credentials", os.Getenv("FASTYGO_SERVER_CREDENTIALS"), "JSON file with bearer credentials and dataset grants")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := factory.Open(ctx, *dsn)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svc := service.NewCoreService(st, st, st, st, st)
	cfg, err := authConfig(*basePath, *offline, os.Getenv("FASTYGO_SERVER_BEARER_TOKEN"), os.Getenv("FASTYGO_SERVER_BEARER_GRANTS"), *credsFile)
	if err != nil {
		log.Fatalf("auth config: %v", err)
	}
	h := httpapi.NewHandler(svc, cfg)

	srv := &http.Server{
		Addr:              *listen,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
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
	fmt.Fprintf(out, "migrated datasets=%d records=%d tombstones=%d blobs=%d idempotency=%d jobs=%d\n",
		rep.Datasets, rep.Records, rep.Tombstones, rep.Blobs, rep.IdempotencyKeys, rep.Jobs)

	if *verify {
		vrep, err := migrate.Verify(ctx, src, dst, opts)
		if err != nil {
			return fmt.Errorf("verify: %w", err)
		}
		fmt.Fprintf(out, "verified datasets=%d records=%d tombstones=%d blobs=%d idempotency=%d jobs=%d\n",
			vrep.Datasets, vrep.Records, vrep.Tombstones, vrep.Blobs, vrep.IdempotencyKeys, vrep.Jobs)
	}
	return nil
}
