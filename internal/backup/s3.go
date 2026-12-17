package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

type s3Object struct {
	Key          string
	Size         int64
	LastModified time.Time
}

type s3Client struct {
	api    *s3.Client
	bucket string
	cfg    Config
}

func newS3Client(cfg Config, hc *http.Client) (*s3Client, error) {
	if err := cfg.ValidateDestination(); err != nil {
		return nil, err
	}
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	ep := cfg.ResolvedEndpoint()
	awsCfg := aws.Config{
		Region:      cfg.ResolvedRegion(),
		Credentials: credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		HTTPClient:  hc,
		RetryMaxAttempts: 3,
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		if ep != "" {
			o.BaseEndpoint = aws.String(ep)
		}
		o.UsePathStyle = cfg.UsePathStyle()
		// Keep maximum compatibility with Cloudflare R2, Backblaze B2, and MinIO.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &s3Client{api: client, bucket: cfg.Bucket, cfg: cfg}, nil
}

func (c *s3Client) redact(err error) error {
	if err == nil {
		return nil
	}
	msg := redactSecrets(err.Error(), c.cfg.SecretAccessKey, c.cfg.Passphrase)
	return errors.New(msg)
}

func (c *s3Client) PutFile(ctx context.Context, key, filePath, contentType string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	_, err = c.api.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		Body:          f,
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("upload %s: %w", key, c.redact(err))
	}
	return nil
}

func (c *s3Client) PutBytes(ctx context.Context, key string, data []byte, contentType string) error {
	size := int64(len(data))
	_, err := c.api.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(size),
		ContentType:   aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("upload %s: %w", key, c.redact(err))
	}
	return nil
}

func (c *s3Client) GetToFile(ctx context.Context, key, dstPath string) (int64, error) {
	out, err := c.api.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return 0, fmt.Errorf("download %s: %w", key, c.redact(err))
	}
	defer out.Body.Close()
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, out.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dstPath)
		return 0, fmt.Errorf("save %s: %w", key, err)
	}
	return n, nil
}

func (c *s3Client) GetBytes(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	out, err := c.api.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, c.redact(err)
	}
	defer out.Body.Close()
	return io.ReadAll(io.LimitReader(out.Body, maxBytes))
}

func (c *s3Client) GetStream(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	out, err := c.api.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("download %s: %w", key, c.redact(err))
	}
	var size int64
	if out.ContentLength != nil {
		size = *out.ContentLength
	}
	return out.Body, size, nil
}

func (c *s3Client) Delete(ctx context.Context, key string) error {
	_, err := c.api.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(c.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete %s: %w", key, c.redact(err))
	}
	return nil
}

func (c *s3Client) List(ctx context.Context, prefix string) ([]s3Object, error) {
	p := s3.NewListObjectsV2Paginator(c.api, &s3.ListObjectsV2Input{
		Bucket: aws.String(c.bucket),
		Prefix: aws.String(prefix),
	})
	var objs []s3Object
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list bucket: %w", c.redact(err))
		}
		for _, o := range page.Contents {
			if o.Key == nil {
				continue
			}
			var sz int64
			if o.Size != nil {
				sz = *o.Size
			}
			var lm time.Time
			if o.LastModified != nil {
				lm = *o.LastModified
			}
			objs = append(objs, s3Object{Key: *o.Key, Size: sz, LastModified: lm})
		}
	}
	return objs, nil
}

// TestConnection verifies write, read, and delete permissions on the bucket by
// uploading a small probe object, reading it back to verify its content, and
// deleting it.
func (c *s3Client) TestConnection(ctx context.Context, prefix string) error {
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	token := hex.EncodeToString(rb[:])
	probeKey := ".mzinbox-probe-" + token
	if p := CleanPrefix(prefix); p != "" {
		probeKey = p + "/" + probeKey
	}
	payload := []byte("mzinbox-backup-probe:" + token)

	if err := c.PutBytes(ctx, probeKey, payload, "text/plain"); err != nil {
		return fmt.Errorf("write test failed: %w", err)
	}
	got, err := c.GetBytes(ctx, probeKey, 1024)
	if err != nil {
		_ = c.Delete(ctx, probeKey)
		return fmt.Errorf("read test failed: %w", err)
	}
	if !bytes.Equal(got, payload) {
		_ = c.Delete(ctx, probeKey)
		return errors.New("read test failed: probe content mismatch")
	}
	if err := c.Delete(ctx, probeKey); err != nil {
		return fmt.Errorf("delete test failed: %w", err)
	}
	return nil
}

func isS3NotFound(err error) bool {
	if err == nil {
		return false
	}
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code := apiErr.ErrorCode()
		return code == "NoSuchKey" || code == "NotFound" || code == "404"
	}
	return false
}
