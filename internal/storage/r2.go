package storage

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"server/internal/config"
)

// R2Client wraps S3-compatible operations for Cloudflare R2.
type R2Client struct {
	client    *s3.Client
	bucket    string
	publicURL string
	keyPrefix string
}

// NewR2Client initializes a Cloudflare R2 client using S3 v2 SDK credentials.
func NewR2Client(ctx context.Context, cfg config.Config) (*R2Client, error) {
	if !cfg.HasR2() {
		return nil, fmt.Errorf("cloudflare R2 credentials are incomplete")
	}

	endpoint := fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.R2AccountID)

	awsCfg, err := awsconfig.LoadDefaultConfig(
		ctx,
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.R2AccessKeyID,
			cfg.R2SecretAccessKey,
			"",
		)),
		awsconfig.WithRegion("auto"),
	)
	if err != nil {
		return nil, fmt.Errorf("load R2 config: %w", err)
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
	})

	return &R2Client{
		client:    client,
		bucket:    cfg.R2BucketName,
		publicURL: cfg.R2PublicURL,
		keyPrefix: strings.Trim(cfg.R2KeyPrefix, "/"),
	}, nil
}

// resolveKey normalizes an object key and applies R2KeyPrefix (e.g. "testing") when configured.
func (r *R2Client) resolveKey(key string) string {
	cleanKey := strings.TrimLeft(key, "/")
	if r.keyPrefix == "" {
		return cleanKey
	}
	if cleanKey == r.keyPrefix || strings.HasPrefix(cleanKey, r.keyPrefix+"/") {
		return cleanKey
	}
	if cleanKey == "" {
		return r.keyPrefix
	}
	return r.keyPrefix + "/" + cleanKey
}

// Upload streams an object to Cloudflare R2 and returns its public URL.
func (r *R2Client) Upload(ctx context.Context, key string, body io.Reader, contentType string) (string, error) {
	resolved := r.resolveKey(key)
	input := &s3.PutObjectInput{
		Bucket:       aws.String(r.bucket),
		Key:          aws.String(resolved),
		Body:         body,
		CacheControl: aws.String("public, max-age=31536000, immutable"),
	}
	if contentType != "" {
		input.ContentType = aws.String(contentType)
	}

	if _, err := r.client.PutObject(ctx, input); err != nil {
		return "", fmt.Errorf("r2 put object %q: %w", resolved, err)
	}

	return r.PublicURL(key), nil
}

// Delete removes an object from Cloudflare R2 by key.
func (r *R2Client) Delete(ctx context.Context, key string) error {
	resolved := r.resolveKey(key)
	_, err := r.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(r.bucket),
		Key:    aws.String(resolved),
	})
	if err != nil {
		return fmt.Errorf("r2 delete object %q: %w", resolved, err)
	}
	return nil
}

// PublicURL builds the CDN/custom-domain URL for an object key.
func (r *R2Client) PublicURL(key string) string {
	resolved := r.resolveKey(key)
	if r.publicURL == "" {
		return resolved
	}
	return r.publicURL + "/" + resolved
}

// DownloadByURL fetches object bytes directly from R2 if url matches this client's PublicURL prefix.
func (r *R2Client) DownloadByURL(ctx context.Context, rawURL string, maxBytes int64) ([]byte, bool, error) {
	if r == nil || r.client == nil || r.publicURL == "" {
		return nil, false, nil
	}
	prefix := strings.TrimRight(r.publicURL, "/") + "/"
	if !strings.HasPrefix(rawURL, prefix) {
		return nil, false, nil
	}
	key := strings.TrimPrefix(rawURL, prefix)
	out, err := r.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(r.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, true, fmt.Errorf("r2 get object %q: %w", key, err)
	}
	defer out.Body.Close()
	if maxBytes <= 0 {
		maxBytes = 8 << 20
	}
	data, err := io.ReadAll(io.LimitReader(out.Body, maxBytes))
	if err != nil {
		return nil, true, fmt.Errorf("r2 read object %q: %w", key, err)
	}
	return data, true, nil
}
