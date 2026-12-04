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
	"trpc.group/trpc-go/trpc-go/log"
	_ "trpc.group/trpc-go/trpc-naming-polarismesh"

	kbv1 "knowledge-base/gen/go/trpc/kb/v1"
	"knowledge-base/pkg/config"
	"knowledge-base/pkg/gitrepo"
	"knowledge-base/pkg/storage"
	"knowledge-base/pkg/store"
	"knowledge-base/services/kb-service/internal/service"
)

func main() {
	// Support up to 64MB frames so binary skill uploads/bundles flow smoothly over tRPC.
	trpc.DefaultMaxFrameSize = 64 * 1024 * 1024

	cfg := config.LoadFromEnv("kb-service")
	if err := config.ExpandEnvInFiles("./conf/trpc_go.yaml", "./conf/polaris.yaml", "/app/conf/trpc_go.yaml", "/app/conf/polaris.yaml"); err != nil {
		log.Fatalf("expand config env failed: %v", err)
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

	st, err := store.New(cfg.MySQLDSN, rdb)
	if err != nil {
		log.Fatalf("init mysql store failed: %v", err)
	}
	defer st.Close()

	if err := st.EnsureDefaultAdmin(context.Background(), cfg.InitAdminUser, cfg.InitAdminPassword); err != nil {
		log.Fatalf("ensure default admin failed: %v", err)
	}

	repo, err := gitrepo.New(cfg.RepoDir, cfg.GiteaContentRepoURL, rdb)
	if err != nil {
		log.Fatalf("init git repo failed: %v", err)
	}

	assets, err := storage.NewMinIO(cfg.MinIOEndpoint, cfg.MinIOAccessKey, cfg.MinIOSecretKey, cfg.MinIOBucket, cfg.MinIOUseSSL)
	if err != nil {
		log.Warnf("init minio warning (%s): %v", cfg.MinIOEndpoint, err)
		assets = nil
	}

	kbSvc := service.NewKBService(cfg, repo, st, assets, rdb)

	if cnt, err := st.CountDocuments(context.Background()); err == nil && cnt == 0 {
		res, err := kbSvc.ReindexAll(context.Background(), &kbv1.ReindexAllRequest{Actor: "system-startup"})
		if err != nil {
			log.Warnf("startup reindex warning: %v", err)
		} else {
			log.Infof("startup reindex complete: %d docs, %d skill files in %dms", res.IndexedDocs, res.IndexedFiles, res.DurationMs)
		}
	}

	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	metricsMux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		resp, err := kbSvc.Health(r.Context(), &kbv1.HealthRequest{})
		if err != nil || !resp.Ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"ok":false}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"service":"kb-service"}`))
	})
	metricsSrv := &http.Server{Addr: cfg.MetricsPort, Handler: metricsMux}
	go func() {
		log.Infof("kb-service metrics listening on %s", cfg.MetricsPort)
		if err := metricsSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Errorf("metrics server error: %v", err)
		}
	}()

	s := trpc.NewServer()
	kbv1.RegisterKnowledgeBaseServiceService(s.Service("trpc.kb.v1.KnowledgeBaseService"), kbSvc)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metricsSrv.Shutdown(ctx)
		_ = s.Close(nil)
	}()

	log.Infof("kb-service starting on %s:19103 (polaris=%s)", cfg.PodIP, cfg.PolarisAddr)
	if err := s.Serve(); err != nil {
		log.Fatalf("tRPC serve failed: %v", err)
	}
}
