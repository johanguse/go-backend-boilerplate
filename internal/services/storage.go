package services

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
)

// StorageService manages file uploads and presigned URLs against Cloudflare R2 or S3.
type StorageService struct {
	client    *s3.Client
	presigner *s3.PresignClient
	bucket    string
	publicURL string
}

// NewStorageService initializes an S3/R2 storage client when credentials are provided.
func NewStorageService(ctx context.Context, endpoint, accessKey, secretKey, bucket, publicURL string) (*StorageService, error) {
	if endpoint == "" || accessKey == "" || secretKey == "" || bucket == "" {
		return &StorageService{}, nil
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("auto"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
	)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})
	return &StorageService{
		client:    client,
		presigner: s3.NewPresignClient(client),
		bucket:    bucket,
		publicURL: strings.TrimRight(publicURL, "/"),
	}, nil
}

// Enabled reports whether object storage credentials are configured.
func (s *StorageService) Enabled() bool {
	return s != nil && s.client != nil && s.bucket != ""
}

// Upload stores a stream in R2/S3 under folder/<uuid><ext> and returns (key, publicURL).
func (s *StorageService) Upload(ctx context.Context, folder, filename, contentType string, body io.Reader) (string, string, error) {
	if !s.Enabled() {
		return "", "", fmt.Errorf("object storage not configured")
	}
	ext := strings.ToLower(filepath.Ext(filename))
	key := fmt.Sprintf("%s/%s%s", strings.Trim(folder, "/"), uuid.NewString(), ext)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", "", err
	}
	return key, s.PublicURL(key), nil
}

// PresignPut returns a temporary upload URL for direct browser uploads.
func (s *StorageService) PresignPut(ctx context.Context, key, contentType string, expires time.Duration) (string, error) {
	if !s.Enabled() {
		return "", fmt.Errorf("object storage not configured")
	}
	res, err := s.presigner.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
	}, s3.WithPresignExpires(expires))
	if err != nil {
		return "", err
	}
	return res.URL, nil
}

// PresignGet returns a temporary download URL for private objects.
func (s *StorageService) PresignGet(ctx context.Context, key string, expires time.Duration) (string, error) {
	if !s.Enabled() {
		return "", fmt.Errorf("object storage not configured")
	}
	res, err := s.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expires))
	if err != nil {
		return "", err
	}
	return res.URL, nil
}

// Delete removes an object by key.
func (s *StorageService) Delete(ctx context.Context, key string) error {
	if !s.Enabled() {
		return fmt.Errorf("object storage not configured")
	}
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	return err
}

// PublicURL formats the public URL for a stored object key.
func (s *StorageService) PublicURL(key string) string {
	if s.publicURL == "" {
		return key
	}
	return s.publicURL + "/" + strings.TrimLeft(key, "/")
}
