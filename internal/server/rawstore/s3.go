package rawstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// bucket keeps files in anything that speaks S3.
type bucket struct {
	client *minio.Client
	name   string
	prefix string
	region string
	host   string
}

func newS3(end *url.URL, name, prefix, region, key, secret string) (Backend, error) {
	creds := credentials.NewChainCredentials([]credentials.Provider{&credentials.EnvAWS{}, &credentials.IAM{}})
	if key != "" {
		creds = credentials.NewStaticV4(key, secret, "")
	}
	client, err := minio.New(end.Host, &minio.Options{Creds: creds, Secure: end.Scheme == "https", Region: region, MaxRetries: 3})
	if err != nil {
		return nil, fmt.Errorf("the endpoint %s cannot be used: %w", end.Host, err)
	}
	return &bucket{client: client, name: name, prefix: prefix, region: region, host: end.Host}, nil
}

func (b *bucket) Prepare(ctx context.Context, create bool) error {
	exists, err := b.client.BucketExists(ctx, b.name)
	if err != nil {
		// A key that may only read and write files is enough: the first file tells.
		if minio.ToErrorResponse(err).Code == "AccessDenied" {
			return nil
		}
		return b.explain(err)
	}
	if exists {
		return nil
	}
	if !create {
		return b.gone(nil)
	}
	err = b.client.MakeBucket(ctx, b.name, minio.MakeBucketOptions{Region: b.region})
	if code := minio.ToErrorResponse(err).Code; err == nil || code == "BucketAlreadyOwnedByYou" || code == "BucketAlreadyExists" {
		return nil
	}
	if minio.ToErrorResponse(err).Code == "AccessDenied" {
		return &Problem{Kind: Gone, Say: "There is no bucket " + b.name + " at " + b.host + ", and this key may not create it.", Fix: "Create the bucket, or check its name.", Err: err}
	}
	return b.explain(err)
}

func (b *bucket) gone(err error) error {
	return &Problem{Kind: Gone, Say: "The bucket " + b.name + " is not at " + b.host + ".", Fix: "Check the name of the bucket and the endpoint.", Err: err}
}

func (b *bucket) Put(ctx context.Context, key string, body io.ReadSeeker, size int64) error {
	// The size goes ahead, so a body that ends early is refused as a whole.
	_, err := b.client.PutObject(ctx, b.name, b.prefix+key, exactly(body, size), size, minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return b.explain(err)
}

func (b *bucket) Create(ctx context.Context, key string, body []byte) error {
	opts := minio.PutObjectOptions{ContentType: "application/octet-stream"}
	opts.SetMatchETagExcept("*")
	_, err := b.client.PutObject(ctx, b.name, b.prefix+key, bytes.NewReader(body), int64(len(body)), opts)
	if status := minio.ToErrorResponse(err).StatusCode; status != http.StatusBadRequest && status != http.StatusNotImplemented {
		return b.explain(err)
	}
	// Some services, such as B2, do not take that condition. Of two callers that both
	// see no file, the last one wins, and the wait lets the other one find out.
	if _, err := b.Size(ctx, key); !errors.Is(err, ErrNotFound) {
		return cmpErr(err, fs.ErrExist)
	}
	if err := b.Put(ctx, key, bytes.NewReader(body), int64(len(body))); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(createWait):
		return nil
	}
}

const createWait = 3 * time.Second

func (b *bucket) Open(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if length == 0 {
		return http.NoBody, nil
	}
	opts := minio.GetObjectOptions{}
	if offset > 0 || length > 0 {
		end := int64(0)
		if length > 0 {
			end = offset + length - 1
		}
		if err := opts.SetRange(offset, end); err != nil {
			return nil, err
		}
	}
	// Core sends one request, at once. GetObject waits for the first read.
	body, _, _, err := (minio.Core{Client: b.client}).GetObject(ctx, b.name, b.prefix+key, opts)
	if err != nil {
		return nil, b.explain(err)
	}
	return body, nil
}

func (b *bucket) Size(ctx context.Context, key string) (int64, error) {
	info, err := b.client.StatObject(ctx, b.name, b.prefix+key, minio.StatObjectOptions{})
	return info.Size, b.explain(err)
}

func (b *bucket) Remove(ctx context.Context, key string) error {
	return b.explain(b.client.RemoveObject(ctx, b.name, b.prefix+key, minio.RemoveObjectOptions{}))
}

func (b *bucket) Close() error { return nil }

func (b *bucket) explain(err error) error {
	if err == nil {
		return nil
	}
	var answer minio.ErrorResponse
	if errors.As(err, &answer) {
		switch answer.Code {
		case "NoSuchKey":
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		case "NoSuchBucket":
			return b.gone(err)
		case "InvalidAccessKeyId", "SignatureDoesNotMatch", "AuthorizationHeaderMalformed", "InvalidSecurity":
			return &Problem{Kind: Denied, Say: b.host + " does not accept the access key or its secret.", Fix: "Check both, and the region.", Err: err}
		case "ExpiredToken", "ExpiredTokenException", "InvalidToken", "TokenRefreshRequired":
			return &Problem{Kind: Expired, Say: "The credentials for " + b.host + " have expired.", Fix: "Give the server new ones and restart it.", Err: err}
		case "RequestTimeTooSkewed":
			return &Problem{Kind: Denied, Say: "The clock of this server is wrong, so " + b.host + " refuses its requests.", Fix: "Set the clock.", Err: err}
		case "AccessDenied", "AllAccessDisabled", "AccountProblem":
			return &Problem{Kind: Denied, Say: "This key may not use the bucket " + b.name + ".", Fix: "Let it read, write and delete objects there.", Err: err}
		case "XMinioStorageFull", "InsufficientStorage", "QuotaExceeded", "XMinioAdminBucketQuotaExceeded", "XMinioQuotaExceeded":
			return &Problem{Kind: Full, Say: "The storage at " + b.host + " is full.", Fix: "Free some space there, or move the files to another place.", Err: err}
		case "SlowDown", "ServiceUnavailable", "InternalError", "XMinioServerNotInitialized":
			return &Problem{Kind: Unreachable, Say: b.host + " cannot answer now.", Fix: "It usually recovers by itself.", Err: err}
		}
	}
	return explainNet(b.host, err)
}

// explainNet says in words why a host did not answer. Other errors pass.
func explainNet(host string, err error) error {
	var known *Problem
	if err == nil || errors.As(err, &known) || errors.Is(err, context.Canceled) || errors.Is(err, ErrNotFound) {
		return err
	}
	var dns *net.DNSError
	var op *net.OpError
	var web *url.Error
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return &Problem{Kind: Unreachable, Say: "There is no host called " + dns.Name + ".", Fix: "Check the address.", Err: err}
	case errors.As(err, &op), errors.As(err, &dns), errors.As(err, &web), errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF):
		return &Problem{Kind: Unreachable, Say: host + " does not answer.", Fix: "Check that it is running and that this server can reach it.", Err: err}
	}
	return err
}

// exactly fails when r does not have size bytes.
func exactly(r io.Reader, size int64) io.Reader {
	left := size
	return readerFunc(func(p []byte) (int, error) {
		n, err := r.Read(p)
		left -= int64(n)
		if left < 0 || (err == io.EOF && left > 0) {
			return n, fmt.Errorf("%d bytes came instead of %d: %w", size-left, size, io.ErrUnexpectedEOF)
		}
		return n, err
	})
}
