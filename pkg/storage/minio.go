package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

var safeFilenameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// AssetStore wraps MinIO S3 object storage.
type AssetStore struct {
	client *minio.Client
	bucket string
}

// NewMinIO creates a MinIO client and ensures the target bucket exists.
func NewMinIO(endpoint, accessKey, secretKey, bucket string, useSSL bool) (*AssetStore, error) {
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: useSSL,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return nil, fmt.Errorf("minio bucket check: %w", err)
	}
	if !exists {
		if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, fmt.Errorf("minio make bucket %s: %w", bucket, err)
		}
	}
	return &AssetStore{client: client, bucket: bucket}, nil
}

// Ping checks whether the MinIO bucket is reachable.
func (a *AssetStore) Ping(ctx context.Context) error {
	_, err := a.client.BucketExists(ctx, a.bucket)
	return err
}

// Upload stores binary bytes under a date-prefixed key and returns the object key.
func (a *AssetStore) Upload(ctx context.Context, filename, contentType string, data []byte) (string, error) {
	cleanName := filepath.Base(strings.TrimSpace(filename))
	if cleanName == "" || cleanName == "." {
		cleanName = "upload.bin"
	}
	cleanName = safeFilenameRe.ReplaceAllString(cleanName, "_")
	key := fmt.Sprintf("%s/%s-%s", time.Now().Format("2006/01"), uuid.NewString()[:8], cleanName)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	_, err := a.client.PutObject(ctx, a.bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return "", err
	}
	return key, nil
}

// Get retrieves an object by key and returns its bytes and content type.
func (a *AssetStore) Get(ctx context.Context, key string) ([]byte, string, error) {
	key = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(key)), "/")
	if key == "" || key == "." || strings.Contains(key, "..") {
		return nil, "", fmt.Errorf("invalid asset key")
	}
	obj, err := a.client.GetObject(ctx, a.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, "", err
	}
	defer obj.Close()

	stat, err := obj.Stat()
	if err != nil {
		return nil, "", err
	}
	data, err := io.ReadAll(obj)
	if err != nil {
		return nil, "", err
	}
	return data, stat.ContentType, nil
}
