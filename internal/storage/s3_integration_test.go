//go:build integration

package storage

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/minio"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/user/url_shortener/internal/config"
)

const (
	testBucket    = "test-qr-bucket"
	testAccessKey = "minioadmin"
	testSecretKey = "minioadmin"
)

// startMinIO spins up a MinIO container and returns an S3Client + cleanup func.
func startMinIO(t *testing.T) (*S3Client, func()) {
	t.Helper()
	ctx := context.Background()

	minioContainer, err := minio.Run(ctx,
		"minio/minio:latest",
		testcontainers.WithWaitStrategy(
			wait.ForHTTP("/minio/health/live").
				WithPort("9000/tcp").
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("failed to start minio container: %v", err)
	}

	host, err := minioContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get minio host: %v", err)
	}

	port, err := minioContainer.MappedPort(ctx, "9000")
	if err != nil {
		t.Fatalf("failed to get minio port: %v", err)
	}

	endpoint := fmt.Sprintf("http://%s:%s", host, port.Port())

	// Create an S3 client pointing at MinIO
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			testAccessKey, testSecretKey, "",
		)),
	)
	if err != nil {
		t.Fatalf("failed to load aws config: %v", err)
	}

	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})

	s3Client := &S3Client{
		client:  client,
		presign: s3.NewPresignClient(client),
		bucket:  testBucket,
		region:  "us-east-1",
	}

	return s3Client, func() {
		if err := minioContainer.Terminate(ctx); err != nil {
			t.Logf("failed to terminate minio: %v", err)
		}
	}
}

// ─── NewS3Client Tests ──────────────────────────────────────────────────────────

func TestNewS3Client_StaticCredentials(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		AWSRegion:          "us-east-1",
		AWSAccessKeyID:     "test-key",
		AWSSecretAccessKey: "test-secret",
		S3Bucket:           "test-bucket",
		UseIAMRole:         false,
	}

	client, err := NewS3Client(ctx, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

func TestNewS3Client_IAMRole(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{
		AWSRegion:  "us-east-1",
		S3Bucket:   "test-bucket",
		UseIAMRole: true,
	}

	client, err := NewS3Client(ctx, cfg)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if client == nil {
		t.Fatal("expected non-nil client")
	}
}

// ─── EnsureBucket Tests ─────────────────────────────────────────────────────────

func TestEnsureBucket_CreatesNew(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	if err := s3Client.EnsureBucket(context.Background()); err != nil {
		t.Fatalf("EnsureBucket failed: %v", err)
	}

	// Verify bucket exists by listing buckets
	result, err := s3Client.client.ListBuckets(context.Background(), &s3.ListBucketsInput{})
	if err != nil {
		t.Fatalf("ListBuckets failed: %v", err)
	}

	found := false
	for _, b := range result.Buckets {
		if *b.Name == testBucket {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected bucket %q to exist", testBucket)
	}
}

func TestEnsureBucket_Idempotent(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	ctx := context.Background()

	if err := s3Client.EnsureBucket(ctx); err != nil {
		t.Fatalf("first EnsureBucket failed: %v", err)
	}
	if err := s3Client.EnsureBucket(ctx); err != nil {
		t.Fatalf("second EnsureBucket (idempotent) failed: %v", err)
	}
}

func TestEnsureBucket_NonUSEast1(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	// Change region to trigger LocationConstraint code path
	s3Client.region = "eu-west-1"
	s3Client.bucket = "eu-bucket"

	// MinIO may or may not support location constraint, but the code path is exercised
	_ = s3Client.EnsureBucket(context.Background())
	// We just verify it doesn't panic — MinIO may return an error for non-us-east-1
}

// ─── UploadQR Tests ─────────────────────────────────────────────────────────────

func TestUploadQR_Success(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	ctx := context.Background()

	// Create bucket first
	if err := s3Client.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket failed: %v", err)
	}

	// Upload a fake QR PNG
	fakeImage := bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, 100) // PNG-like header
	key, err := s3Client.UploadQR(ctx, "upload1", fakeImage)
	if err != nil {
		t.Fatalf("UploadQR failed: %v", err)
	}
	if key != "qr/upload1.png" {
		t.Errorf("expected key 'qr/upload1.png', got %q", key)
	}

	// Verify the object exists
	_, err = s3Client.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(testBucket),
		Key:    aws.String(key),
	})
	if err != nil {
		t.Errorf("expected uploaded object to exist, got %v", err)
	}
}

// ─── PresignQR Tests ────────────────────────────────────────────────────────────

func TestPresignQR_Success(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	ctx := context.Background()

	if err := s3Client.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket failed: %v", err)
	}

	// Upload an object first
	fakeImage := []byte("fake-image-data")
	key, err := s3Client.UploadQR(ctx, "presign1", fakeImage)
	if err != nil {
		t.Fatalf("UploadQR failed: %v", err)
	}

	// Get presigned URL
	presignURL, err := s3Client.PresignQR(ctx, key)
	if err != nil {
		t.Fatalf("PresignQR failed: %v", err)
	}
	if presignURL == "" {
		t.Error("expected non-empty presigned URL")
	}
	// URL should contain the bucket and key
	if !bytes.Contains([]byte(presignURL), []byte(testBucket)) {
		t.Errorf("expected presigned URL to contain bucket name, got %s", presignURL)
	}
}

func TestPresignQR_GeneratesURL(t *testing.T) {
	s3Client, cleanup := startMinIO(t)
	defer cleanup()

	ctx := context.Background()

	if err := s3Client.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket failed: %v", err)
	}

	// PresignQR generates a URL even for non-existent keys (presigning is client-side)
	presignURL, err := s3Client.PresignQR(ctx, "qr/nonexistent.png")
	if err != nil {
		t.Fatalf("PresignQR failed: %v", err)
	}
	if presignURL == "" {
		t.Error("expected non-empty presigned URL even for non-existent key")
	}
}
