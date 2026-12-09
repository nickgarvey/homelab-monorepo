// Package downloads keeps a session's downloads when it ends: the tar stream
// of the VM's download folder is unpacked on the fly and each file put in the
// bucket under <session>/, streamed, so a large file never sits in memory or
// on disk here. S3 is the RGW bucket; tests use any Store.
package downloads

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// Store puts one object, reading body to its end.
type Store interface {
	Put(ctx context.Context, key string, body io.Reader) error
}

// Summary is what one export stored.
type Summary struct {
	Files int
	Bytes int64
}

// Export reads a tar stream and puts each regular file in st as
// <prefix>/<path in the archive>. Chromium's unfinished downloads
// (*.crdownload) are left out.
func Export(ctx context.Context, st Store, prefix string, r io.Reader) (Summary, error) {
	var sum Summary
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return sum, nil
		}
		if err != nil {
			return sum, fmt.Errorf("reading the archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if name == "." || strings.HasPrefix(name, "../") || path.IsAbs(name) || strings.HasSuffix(name, ".crdownload") {
			continue
		}
		if err := st.Put(ctx, prefix+"/"+name, tr); err != nil {
			return sum, fmt.Errorf("storing %s: %w", name, err)
		}
		sum.Files++
		sum.Bytes += hdr.Size
	}
}

// S3 is a bucket on RGW.
type S3 struct {
	Client *s3.Client
	Bucket string
	up     *manager.Uploader
}

// NewS3 makes the client from the environment, as the AWS SDK does: in the
// pod a web identity (its JWT-SVID, kept in a file by spiffe-helper) traded
// for the role's credentials through RGW's STS.
func NewS3(ctx context.Context, endpoint, bucket string) (*S3, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
		// RGW does not take the SDK's default trailing checksums on
		// streamed uploads.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	up := manager.NewUploader(client, func(u *manager.Uploader) {
		// Parts are buffered in memory: 2 x 16 MiB at most.
		u.PartSize = 16 << 20
		u.Concurrency = 2
	})
	return &S3{Client: client, Bucket: bucket, up: up}, nil
}

// Ensure creates the bucket if it is missing and makes every object in it
// expire after days.
func (s *S3) Ensure(ctx context.Context, days int32) error {
	_, err := s.Client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(s.Bucket)})
	if err != nil && errorCode(err) != "BucketAlreadyOwnedByYou" && errorCode(err) != "BucketAlreadyExists" {
		return fmt.Errorf("creating bucket %s: %w", s.Bucket, err)
	}
	_, err = s.Client.PutBucketLifecycleConfiguration(ctx, &s3.PutBucketLifecycleConfigurationInput{
		Bucket: aws.String(s.Bucket),
		LifecycleConfiguration: &types.BucketLifecycleConfiguration{Rules: []types.LifecycleRule{{
			ID:         aws.String("expire"),
			Status:     types.ExpirationStatusEnabled,
			Filter:     &types.LifecycleRuleFilter{Prefix: aws.String("")},
			Expiration: &types.LifecycleExpiration{Days: aws.Int32(days)},
		}}},
	})
	if err != nil {
		return fmt.Errorf("setting the expiry of %s: %w", s.Bucket, err)
	}
	return nil
}

func (s *S3) Put(ctx context.Context, key string, body io.Reader) error {
	ct := mime.TypeByExtension(path.Ext(key))
	if ct == "" {
		ct = "application/octet-stream"
	}
	_, err := s.up.Upload(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.Bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(ct),
	})
	return err
}

func errorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

// Timeout bounds one session's export.
const Timeout = 30 * time.Minute
