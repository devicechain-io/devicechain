// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package parquetstore makes one charged request at a time to a pinned export destination.
package parquetstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/logging"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/egress/awscfg"
)

const (
	MaxBytes = 16 << 20
	timeout  = 30 * time.Second
)

var (
	ErrAccess      = errors.New("access refused")
	ErrNotFound    = errors.New("not found")
	ErrExists      = errors.New("already exists")
	ErrThrottled   = errors.New("throttled")
	ErrUnreachable = errors.New("unreachable")
	ErrBlocked     = errors.New("address blocked")
	ErrTooLarge    = errors.New("too large")
	ErrOther       = errors.New("destination error")
)

type Client struct {
	api    *s3.Client
	tr     *http.Transport
	bucket string
	prefix string
}

// Only generated paths, including day=YYYY-MM-DD partitions. Exclude dot
// segments, escapes, empty segments and bucket ARNs.
var (
	name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*$`)
	path = regexp.MustCompile(`^([a-zA-Z0-9_-][a-zA-Z0-9_.=-]*/)*[a-zA-Z0-9_-][a-zA-Z0-9_.=-]*/?$`)
)

// New takes an operator-approved HTTPS origin and an exclusive slash-terminated prefix.
func New(g *egress.Guard, endpoint, region, bucket, prefix, id, secret string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || endpoint != "https://"+u.Host ||
		g == nil || !name.MatchString(region) || !name.MatchString(bucket) || id == "" || secret == "" ||
		!strings.HasSuffix(prefix, "/") || !path.MatchString(prefix) {
		return nil, ErrOther
	}
	cfg, tr := awscfg.New(g, region, id, secret, u, MaxBytes)
	// One admission buys one fresh HTTP/1 connection. A pooled connection
	// can replay a request and HTTP/2 can resubmit a refused stream.
	tr.DisableKeepAlives = true
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	if tr.TLSClientConfig == nil {
		tr.TLSClientConfig = &tls.Config{}
	}
	tr.TLSClientConfig.NextProtos = []string{"http/1.1"}
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
	cfg.Logger = logging.Nop{}
	cfg.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	cfg.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	h := cfg.HTTPClient.(*http.Client)
	h.Transport = destination{h.Transport, u.Host}
	api := s3.NewFromConfig(cfg, func(o *s3.Options) { o.UsePathStyle = true })
	return &Client{api, tr, bucket, prefix}, nil
}

// Check the resolved target too, even for buckets with special SDK routing.
type destination struct {
	http.RoundTripper
	host string
}

func (d destination) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != d.host {
		return nil, ErrBlocked
	}
	resp, err := d.RoundTripper.RoundTrip(r)
	if err == nil && resp.StatusCode > 200 && resp.StatusCode < 300 {
		resp.Body.Close()
		return nil, ErrOther
	}
	return resp, err
}

func (c *Client) contains(k string) bool {
	return strings.HasPrefix(k, c.prefix) && path.MatchString(k)
}

type Outcome uint8

const (
	Uncertain Outcome = iota
	Stored
	Exists
)

// PutNew never overwrites. Verify the frozen length and digest by Get after
// any outcome before advancing a run, including after a lost reply.
func (c *Client) PutNew(ctx context.Context, key string, data []byte, sum [sha256.Size]byte) (Outcome, error) {
	if !c.contains(key) {
		return Uncertain, ErrOther
	}
	if len(data) > MaxBytes {
		return Uncertain, ErrTooLarge
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := c.api.PutObject(ctx, &s3.PutObjectInput{
		Bucket:         &c.bucket,
		Key:            &key,
		Body:           bytes.NewReader(data),
		IfNoneMatch:    aws.String("*"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum[:])),
	})
	if err == nil {
		return Stored, nil
	}
	err = safe(err)
	if err == ErrExists {
		return Exists, ErrExists
	}
	return Uncertain, err
}

// Get requires a known length. With chunked transfer even a one-byte
// oversize probe could exceed the verification reservation.
func (c *Client) Get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if !c.contains(key) || maxBytes < 0 {
		return nil, ErrOther
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := c.api.GetObject(ctx, &s3.GetObjectInput{Bucket: &c.bucket, Key: &key})
	if err != nil {
		return nil, safe(err)
	}
	defer out.Body.Close()
	if out.ContentLength == nil || *out.ContentLength < 0 || *out.ContentLength > min(maxBytes, MaxBytes) {
		return nil, ErrTooLarge
	}
	b := make([]byte, *out.ContentLength)
	if _, err := io.ReadFull(out.Body, b); err != nil {
		return nil, ErrUnreachable
	}
	return b, nil
}

// List returns one page of full keys. An empty continuation ends the scan.
func (c *Client) List(ctx context.Context, prefix, continuation string, limit int32) ([]string, string, error) {
	if !c.contains(prefix) || limit < 1 || limit > 1000 {
		return nil, "", ErrOther
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	in := &s3.ListObjectsV2Input{Bucket: &c.bucket, Prefix: &prefix, MaxKeys: &limit}
	if continuation != "" {
		in.ContinuationToken = &continuation
	}
	out, err := c.api.ListObjectsV2(ctx, in)
	if err != nil {
		return nil, "", safe(err)
	}
	next := aws.ToString(out.NextContinuationToken)
	if out.IsTruncated == nil || *out.IsTruncated != (next != "") ||
		len(out.Contents) > int(limit) || next != "" && next == continuation {
		return nil, "", ErrOther
	}
	keys := make([]string, 0, len(out.Contents))
	for _, obj := range out.Contents {
		k := aws.ToString(obj.Key)
		if !c.contains(k) || !strings.HasPrefix(k, prefix) {
			return nil, "", ErrOther
		}
		keys = append(keys, k)
	}
	return keys, next, nil
}

// Never return the SDK error, even wrapped. The peer controls the message.
func safe(err error) error {
	var resp *smithyhttp.ResponseError
	var send *smithyhttp.RequestSendError
	switch {
	case errors.Is(err, egress.ErrBlocked), errors.Is(err, ErrBlocked):
		return ErrBlocked
	case errors.Is(err, egress.ErrAWSBodyCap):
		return ErrTooLarge
	case errors.As(err, &resp):
		switch resp.HTTPStatusCode() {
		case 401, 403:
			return ErrAccess
		case 404:
			// A missing bucket or a wrong endpoint also answers 404. Only a
			// missing object may lead to a file being written off.
			var api smithy.APIError
			if errors.As(err, &api) && api.ErrorCode() == "NoSuchKey" {
				return ErrNotFound
			}
			return ErrOther
		case 412:
			return ErrExists
		case 429, 503:
			return ErrThrottled
		case 0, 408, 502, 504:
			return ErrUnreachable
		}
	case errors.As(err, &send), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return ErrUnreachable
	}
	return ErrOther
}
