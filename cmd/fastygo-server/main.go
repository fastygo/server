package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fastygo/server/pkg/httpapi"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/factory"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	basePath := flag.String("base-path", "/api/v1", "REST API base path")
	dsn := flag.String("dsn", os.Getenv("FASTYGO_SERVER_DSN"), "Store DSN (memory://, sqlite://..., postgres://..., mariadb://...)")
	offline := flag.Bool("offline", true, "Run in local single-user offline mode")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := factory.Open(ctx, *dsn)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svc := service.NewCoreService(st, st, st, st, st)
	h := httpapi.NewHandler(svc, httpapi.Config{
		BasePath:    *basePath,
		BearerToken: os.Getenv("FASTYGO_SERVER_BEARER_TOKEN"),
		OfflineMode: *offline,
	})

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
