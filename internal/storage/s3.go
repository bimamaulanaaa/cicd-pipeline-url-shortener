package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/user/url_shortener/internal/config"
	"github.com/user/url_shortener/internal/tracing"
)

var tracer = otel.Tracer("github.com/user/url_shortener/internal/storage")

const (
	attrRPCSystem   = "rpc.system"
	attrRPCService  = "rpc.service"
	attrS3Bucket    = "aws.s3.bucket"
	rpcSystemAWSAPI = "aws-api"
	rpcServiceS3    = "S3"
)

type S3Client struct {
	client  *s3.Client
	presign *s3.PresignClient
	bucket  string
	region  string
}

func NewS3Client(ctx context.Context, cfg *config.Config) (*S3Client, error) {
	var awsCfg aws.Config
	var err error

	if cfg.UseIAMRole {
		awsCfg, err = awsconfig.LoadDefaultConfig(ctx,
			awsconfig.WithRegion(cfg.AWSRegion),
			awsconfig.WithCredentialsProvider(ec2rolecreds.New()),
		)
	} else {
		awsCfg, err = awsconfig.LoadDefaultConfig(ctx,
			awsconfig.WithRegion(cfg.AWSRegion),
			awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
				cfg.AWSAccessKeyID,
				cfg.AWSSecretAccessKey,
				"",
			)),
		)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	client := s3.NewFromConfig(awsCfg)
	return &S3Client{
		client:  client,
		presign: s3.NewPresignClient(client),
		bucket:  cfg.S3Bucket,
		region:  cfg.AWSRegion,
	}, nil
}

// EnsureBucket creates the S3 bucket if it does not already exist. HeadBucket
// is consulted first so a bucket that already exists costs one cheap API call
// instead of provoking a CreateBucket error (which is rate-limited and noisy
// in CloudTrail).
func (s *S3Client) EnsureBucket(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "storage.S3.EnsureBucket",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrRPCSystem, rpcSystemAWSAPI),
			attribute.String(attrRPCService, rpcServiceS3),
			attribute.String(attrS3Bucket, s.bucket),
		),
	)
	defer func() { tracing.EndSpan(span, err) }()

	_, err = s.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(s.bucket),
	})
	if err == nil {
		return nil
	}

	var notFound *types.NotFound
	if !errors.As(err, &notFound) {
		// Any error other than 404 is fatal (e.g. 403 means the bucket exists
		// but we lack permission — creating won't fix that).
		return fmt.Errorf("failed to head bucket %q: %w", s.bucket, err)
	}

	input := &s3.CreateBucketInput{
		Bucket: aws.String(s.bucket),
	}
	// us-east-1 is the default region — including LocationConstraint causes an error.
	if s.region != "us-east-1" {
		input.CreateBucketConfiguration = &types.CreateBucketConfiguration{
			LocationConstraint: types.BucketLocationConstraint(s.region),
		}
	}

	if _, err := s.client.CreateBucket(ctx, input); err != nil {
		var owned *types.BucketAlreadyOwnedByYou
		var exists *types.BucketAlreadyExists
		if errors.As(err, &owned) || errors.As(err, &exists) {
			return nil
		}
		return fmt.Errorf("failed to create bucket %q: %w", s.bucket, err)
	}
	return nil
}

// UploadQR uploads a QR code PNG to S3 under qr/{shortCode}.png and returns the object key.
func (s *S3Client) UploadQR(ctx context.Context, shortCode string, imageBytes []byte) (_ string, err error) {
	key := fmt.Sprintf("qr/%s.png", shortCode)

	ctx, span := tracer.Start(ctx, "storage.S3.UploadQR",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrRPCSystem, rpcSystemAWSAPI),
			attribute.String(attrRPCService, rpcServiceS3),
			attribute.String("rpc.method", "PutObject"),
			attribute.String(attrS3Bucket, s.bucket),
			attribute.String("aws.s3.key", key),
			attribute.Int("aws.s3.body_bytes", len(imageBytes)),
		),
	)
	defer func() { tracing.EndSpan(span, err) }()

	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(imageBytes),
		ContentType: aws.String("image/png"),
	})
	if err != nil {
		return "", fmt.Errorf("failed to upload QR code for %q: %w", shortCode, err)
	}
	return key, nil
}

// PresignQR returns a 15-minute presigned GET URL for the given S3 object key.
func (s *S3Client) PresignQR(ctx context.Context, s3Key string) (_ string, err error) {
	ctx, span := tracer.Start(ctx, "storage.S3.PresignQR",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String(attrRPCSystem, rpcSystemAWSAPI),
			attribute.String(attrRPCService, rpcServiceS3),
			attribute.String("rpc.method", "PresignGetObject"),
			attribute.String(attrS3Bucket, s.bucket),
			attribute.String("aws.s3.key", s3Key),
		),
	)
	defer func() { tracing.EndSpan(span, err) }()

	req, err := s.presign.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(s3Key),
	}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", fmt.Errorf("failed to presign QR URL for %q: %w", s3Key, err)
	}
	return req.URL, nil
}
