package blob

import (
	"context"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// TestLiveS3 reads the real bucket when WOWAH_S3_BUCKET is set, with the
// SDK's usual environment (on talos: AWS_PROFILE=wow-ah, the read-only key,
// and AWS_ENDPOINT_URL_S3=https://rgw.home.garvey.sh). It only reads.
func TestLiveS3(t *testing.T) {
	bucket := os.Getenv("WOWAH_S3_BUCKET")
	if bucket == "" {
		t.Skip("WOWAH_S3_BUCKET not set")
	}
	ctx := context.Background()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("default"))
	if err != nil {
		t.Fatal(err)
	}
	s := &S3{Client: s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.UsePathStyle = true
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	}), Bucket: bucket}
	n, err := s.Size(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Exists(ctx, "no/such/key"); err != nil || ok {
		t.Fatalf("Exists of a missing key: %v %v", ok, err)
	}
	if _, err := s.Get(ctx, "no/such/key"); err != ErrNotFound {
		t.Fatalf("Get of a missing key: %v, want ErrNotFound", err)
	}
	t.Logf("bucket %s: %d bytes", bucket, n)
}
