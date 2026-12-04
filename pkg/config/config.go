package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	ServiceName string
	Version     string

	// Network / Polaris
	PodIP           string
	PolarisAddr     string
	KBServiceTarget string
	HTTPPort        string
	MetricsPort     string

	// Bootstrap Admin & Auth
	AuthMode          string
	AuthToken         string
	InitAdminUser     string
	InitAdminPassword string

	// Storage & Dependencies
	RepoDir             string
	MaxGitBinaryBytes   int
	CLIBinDir           string
	GiteaContentRepoURL string
	GiteaWebBaseURL     string

	MySQLDSN      string
	RedisAddr     string
	RedisPassword string
	RedisDB       int

	MinIOEndpoint  string
	MinIOAccessKey string
	MinIOSecretKey string
	MinIOBucket    string
	MinIOUseSSL    bool
}

// LoadFromEnv loads configuration with sane defaults for local development and Docker Compose.
func LoadFromEnv(serviceName string) *Config {
	podIP := strings.TrimSpace(os.Getenv("POD_IP"))
	if podIP == "" {
		podIP = DetectOutboundIP()
		_ = os.Setenv("POD_IP", podIP)
	}

	polarisAddr := getEnvOrDefault("POLARIS_ADDR", "192.168.137.240:8091")
	_ = os.Setenv("POLARIS_ADDR", polarisAddr)

	redisDB, _ := strconv.Atoi(getEnvOrDefault("REDIS_DB", "3"))
	minioSSL := strings.EqualFold(os.Getenv("MINIO_USE_SSL"), "true")
	maxGitBin, _ := strconv.Atoi(getEnvOrDefault("MAX_GIT_BINARY_BYTES", strconv.Itoa(2*1024*1024)))
	if maxGitBin <= 0 {
		maxGitBin = 2 * 1024 * 1024
	}

	defaultMetrics := ":19193"
	if serviceName == "kb-gateway" {
		defaultMetrics = ":18190"
	}

	return &Config{
		ServiceName:         serviceName,
		Version:             getEnvOrDefault("APP_VERSION", "0.2.0"),
		PodIP:               podIP,
		PolarisAddr:         polarisAddr,
		KBServiceTarget:     getEnvOrDefault("KB_SERVICE_TARGET", "polarismesh://trpc.kb.v1.KnowledgeBaseService"),
		HTTPPort:            getEnvOrDefault("HTTP_PORT", ":18180"),
		MetricsPort:         getEnvOrDefault("METRICS_PORT", defaultMetrics),
		AuthMode:            strings.ToLower(getEnvOrDefault("AUTH_MODE", "rbac")),
		AuthToken:           os.Getenv("KB_AUTH_TOKEN"),
		InitAdminUser:       getEnvOrDefault("INIT_ADMIN_USER", "admin"),
		InitAdminPassword:   getEnvOrDefault("INIT_ADMIN_PASSWORD", "admin123"),
		RepoDir:             getEnvOrDefault("KB_REPO_DIR", "./data/repo"),
		MaxGitBinaryBytes:   maxGitBin,
		CLIBinDir:           getEnvOrDefault("KB_CLI_BIN_DIR", "/app/cli-bin"),
		GiteaContentRepoURL: strings.TrimSpace(os.Getenv("GITEA_CONTENT_REPO_URL")),
		GiteaWebBaseURL:     strings.TrimSpace(os.Getenv("GITEA_WEB_BASE_URL")),
		MySQLDSN:            getEnvOrDefault("MYSQL_DSN", "root:root@tcp(127.0.0.1:3306)/knowledge_base?parseTime=true&charset=utf8mb4&loc=Local"),
		RedisAddr:           getEnvOrDefault("REDIS_ADDR", "127.0.0.1:6379"),
		RedisPassword:       os.Getenv("REDIS_PASSWORD"),
		RedisDB:             redisDB,
		MinIOEndpoint:       getEnvOrDefault("MINIO_ENDPOINT", "127.0.0.1:9000"),
		MinIOAccessKey:      getEnvOrDefault("MINIO_ACCESS_KEY", "minioadmin"),
		MinIOSecretKey:      getEnvOrDefault("MINIO_SECRET_KEY", "minioadmin"),
		MinIOBucket:         getEnvOrDefault("MINIO_BUCKET", "kb-assets"),
		MinIOUseSSL:         minioSSL,
	}
}

func getEnvOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// DetectOutboundIP returns the first non-loopback IPv4 address for container registration in Polaris.
func DetectOutboundIP() string {
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && !ipNet.IP.IsLoopback() {
				if v4 := ipNet.IP.To4(); v4 != nil {
					return v4.String()
				}
			}
		}
	}
	return "127.0.0.1"
}

// ExpandEnvInFiles replaces ${VAR} placeholders inside tRPC/Polaris YAML config files before server startup.
func ExpandEnvInFiles(paths ...string) error {
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("read config %s: %w", p, err)
		}
		expanded := os.ExpandEnv(string(data))
		if expanded != string(data) {
			if err := os.WriteFile(p, []byte(expanded), 0644); err != nil {
				return fmt.Errorf("write expanded config %s: %w", p, err)
			}
		}
	}
	return nil
}
