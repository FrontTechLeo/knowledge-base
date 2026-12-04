package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	trpc "trpc.group/trpc-go/trpc-go"
	"trpc.group/trpc-go/trpc-go/client"
	"trpc.group/trpc-go/trpc-go/log"
	_ "trpc.group/trpc-go/trpc-naming-polarismesh"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
	"knowledge-base/services/kb-gateway/internal/httpapi"
	"knowledge-base/services/kb-gateway/internal/mcpserver"
)

func main() {
	trpc.DefaultMaxFrameSize = 64 * 1024 * 1024

	cfg := config.LoadFromEnv("kb-gateway")
	_ = os.Setenv("KB_SERVICE_TARGET", cfg.KBServiceTarget)

	if err := config.ExpandEnvInFiles("./conf/trpc_go.yaml", "./conf/polaris.yaml", "/app/conf/trpc_go.yaml", "/app/conf/polaris.yaml"); err != nil {
		log.Fatalf("expand config env failed: %v", err)
	}

	trpcCfgPath := "./conf/trpc_go.yaml"
	if _, err := os.Stat(trpcCfgPath); err != nil {
		trpcCfgPath = "/app/conf/trpc_go.yaml"
	}

	trpcCfg, err := trpc.LoadConfig(trpcCfgPath)
	if err != nil {
		log.Fatalf("load trpc config (%s) failed: %v", trpcCfgPath, err)
	}
	trpc.SetGlobalConfig(trpcCfg)
	closePlugins, err := trpc.SetupPlugins(trpcCfg.Plugins)
	if err != nil {
		log.Fatalf("setup trpc plugins failed: %v", err)
	}
	defer func() { _ = closePlugins() }()
	if err := trpc.SetupClients(&trpcCfg.Client); err != nil {
		log.Fatalf("setup trpc clients failed: %v", err)
	}

	var rdb *redis.Client
	if cfg.RedisAddr != "" {
		rdb = redis.NewClient(&redis.Options{
			Addr:     cfg.RedisAddr,
			Password: cfg.RedisPassword,
			DB:       cfg.RedisDB,
		})
		if err := rdb.Ping(context.Background()).Err(); err != nil {
			log.Warnf("redis ping warning (%s): %v", cfg.RedisAddr, err)
		}
	}

	kbClient := kbv1.NewKnowledgeBaseServiceClientProxy(client.WithTarget(cfg.KBServiceTarget))
	mcpHandler := mcpserver.NewHandler(kbClient)
	apiServer := httpapi.NewServer(cfg, kbClient, mcpHandler, rdb)

	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsSrv := &http.Server{Addr: cfg.MetricsPort, Handler: metricsMux}
	go func() {
		log.Infof("kb-gateway metrics listening on %s", cfg.MetricsPort)
		if err := metricsSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Errorf("metrics server error: %v", err)
		}
	}()

	srv := &http.Server{
		Addr:              cfg.HTTPPort,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = metricsSrv.Shutdown(ctx)
	}()

	log.Infof("kb-gateway listening on %s (target=%s, auth=%s)", cfg.HTTPPort, cfg.KBServiceTarget, cfg.AuthMode)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("gateway HTTP server failed: %v", err)
	}
}
