package storage

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/mudler/xlog"
)

var _ Presigner = (*S3Store)(nil)

// S3Store implements ObjectStore backed by an S3-compatible service (AWS S3 or MinIO).
type S3Store struct {
	client *s3.Client
	bucket string

	// sse is the encryption a presigned upload asks for, once sseKnown: the
	// refusal of an upload reaches the uploader and not this process, so the
	// endpoint is asked once, before the first URL.
	sseMu    sync.Mutex
	sseKnown bool
	sse      types.ServerSideEncryption
}

// S3Config holds S3 connection parameters.
type S3Config struct {
	Endpoint        string // e.g. "http://minio:9000" (empty for AWS S3)
	Region          string // e.g. "us-east-1"
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	ForcePathStyle  bool // required for MinIO
}

// NewS3Store creates a new S3-backed ObjectStore.
func NewS3Store(ctx context.Context, cfg S3Config) (*S3Store, error) {
	var opts []func(*awsconfig.LoadOptions) error

	if cfg.Region != "" {
		opts = append(opts, awsconfig.WithRegion(cfg.Region))
	} else {
		opts = append(opts, awsconfig.WithRegion("us-east-1"))
	}

	if cfg.AccessKeyID != "" && cfg.SecretAccessKey != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		))
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("loading AWS config: %w", err)
	}

	var s3Opts []func(*s3.Options)
	if cfg.Endpoint != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
			o.UsePathStyle = cfg.ForcePathStyle
		})
	}

	client := s3.NewFromConfig(awsCfg, s3Opts...)

	return &S3Store{
		client: client,
		bucket: cfg.Bucket,
	}, nil
}

func (s *S3Store) Put(ctx context.Context, key string, r io.Reader) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
		Body:   r,
		Metadata: map[string]string{
			"created-at": time.Now().UTC().Format(time.RFC3339),
		},
	})
	if err != nil {
		return fmt.Errorf("putting object %s: %w", key, err)
	}
	return nil
}

func (s *S3Store) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("getting object %s: %w", key, err)
	}
	return out.Body, nil
}

func (s *S3Store) Head(ctx context.Context, key string) (*ObjectMeta, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, fmt.Errorf("head %s: %w", key, err)
	}
	return &ObjectMeta{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		LastModified: aws.ToTime(out.LastModified),
		Metadata:     out.Metadata,
	}, nil
}

func (s *S3Store) Exists(ctx context.Context, key string) (bool, error) {
	_, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		var notFound *types.NotFound
		if errors.As(err, &notFound) {
			return false, nil
		}
		// Could also be a NoSuchKey wrapped differently; check the error message
		var noSuchKey *types.NoSuchKey
		if errors.As(err, &noSuchKey) {
			return false, nil
		}
		return false, fmt.Errorf("checking existence of %s: %w", key, err)
	}
	return true, nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("deleting object %s: %w", key, err)
	}
	return nil
}

// Close implements io.Closer. The underlying AWS S3 client does not hold
// persistent connections that need explicit cleanup, so this is a no-op.
func (s *S3Store) Close() error { return nil }

func (s *S3Store) List(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(prefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listing objects with prefix %s: %w", prefix, err)
		}
		for _, obj := range page.Contents {
			keys = append(keys, *obj.Key)
		}
	}
	return keys, nil
}

// PresignPut implements Presigner.
func (s *S3Store) PresignPut(ctx context.Context, key string, size int64, sha256 string, ttl time.Duration) (string, http.Header, error) {
	sum, err := hex.DecodeString(sha256)
	if err != nil || len(sum) != 32 {
		return "", nil, fmt.Errorf("presigning the upload of %s: %q is not a sha256", key, sha256)
	}
	sse, err := s.uploadEncryption(ctx, key)
	if err != nil {
		return "", nil, err
	}
	presign := s3.NewPresignClient(s.client, s3.WithPresignExpires(ttl), func(o *s3.PresignOptions) {
		// Keep the checksum a signed header. In the query string, some
		// S3-compatible servers ignore it and take any content.
		o.Presigner = v4.NewSigner(func(so *v4.SignerOptions) {
			so.DisableURIPathEscaping = true
			so.DisableHeaderHoisting = true
		})
	})
	req, err := presign.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:               aws.String(s.bucket),
		Key:                  aws.String(key),
		ContentLength:        aws.Int64(size),
		ChecksumSHA256:       aws.String(base64.StdEncoding.EncodeToString(sum)),
		ServerSideEncryption: sse,
	})
	if err != nil {
		return "", nil, fmt.Errorf("presigning the upload of %s: %w", key, err)
	}
	h := req.SignedHeader.Clone()
	// The HTTP client of the uploader sets both from the URL and the body.
	h.Del("Host")
	h.Del("Content-Length")
	return req.URL, h, nil
}

// PresignGet implements Presigner.
func (s *S3Store) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	req, err := s3.NewPresignClient(s.client, s3.WithPresignExpires(ttl)).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return "", fmt.Errorf("presigning the download of %s: %w", key, err)
	}
	return req.URL, nil
}

// uploadEncryption says which server-side encryption the endpoint takes:
// AES256, or none when it refuses that, which leaves the default of the
// bucket. It stores an empty object next to key to find out, once.
func (s *S3Store) uploadEncryption(ctx context.Context, key string) (types.ServerSideEncryption, error) {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseKnown {
		return s.sse, nil
	}
	probe := key + ".sse-probe"
	put := func(sse types.ServerSideEncryption) error {
		_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(s.bucket), Key: aws.String(probe), Body: strings.NewReader(""), ServerSideEncryption: sse,
		})
		return err
	}
	sse := types.ServerSideEncryptionAes256
	if err := put(sse); err != nil {
		// Only an answer of the endpoint is a refusal, and only when the same
		// upload without encryption works. Anything else is tried again.
		var refused interface{ ErrorCode() string }
		if !errors.As(err, &refused) {
			return "", fmt.Errorf("checking the encryption of the object store: %w", err)
		}
		sse = ""
		if err := put(sse); err != nil {
			return "", fmt.Errorf("checking the encryption of the object store: %w", err)
		}
		xlog.Info("The object store refuses AES256 server-side encryption; uploads use the default of the bucket", "bucket", s.bucket, "code", refused.ErrorCode())
	}
	if err := s.Delete(ctx, probe); err != nil {
		xlog.Warn("Could not delete the encryption probe of the object store", "key", probe, "error", err)
	}
	s.sse, s.sseKnown = sse, true
	return sse, nil
}
