// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/devicechain-io/dc-microservice/egress/awscfg"
	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
)

// maxAWSResponseBytes caps one AWS response body. A Publish or SendMessage answer is a few
// hundred bytes; an endpoint override pointing somewhere hostile could otherwise stream
// without end into the SDK's decoder.
//
// It is deliberately well below maxInboundBytesPerConn, the cap on everything the
// connection receives: the body cap is the one that fires on an oversized response, with
// its own error, and the connection's stays the backstop for headers and TLS records.
const maxAWSResponseBytes = 256 << 10

func (s *Sender) awsConfig(log *dialLog, a connectorspec.AWSTarget) (aws.Config, *http.Transport) {
	cfg, tr := awscfg.New(s.guard, a.Region, a.AccessKeyID, a.SecretAccessKey, a.Endpoint, maxAWSResponseBytes)
	tr.DialContext = s.dial(log)
	h := cfg.HTTPClient.(*http.Client)
	h.Transport = bodyCap{next: h.Transport}
	return cfg, tr
}

func (s *Sender) sendSNS(ctx context.Context, log *dialLog, t connectorspec.SNSTarget, payload []byte, idempotencyKey string) error {
	cfg, tr := s.awsConfig(log, t.AWSTarget)
	defer tr.CloseIdleConnections()
	in := &sns.PublishInput{TopicArn: aws.String(t.TopicARN), Message: aws.String(string(payload))}
	if idempotencyKey != "" {
		in.MessageAttributes = map[string]snstypes.MessageAttributeValue{
			"idempotency_key": {DataType: aws.String("String"), StringValue: aws.String(idempotencyKey)},
		}
	}
	_, err := sns.NewFromConfig(cfg).Publish(ctx, in)
	return err
}

// sendSQS sends one message. The queue URL names the queue in the request body; the client
// dials the regional endpoint (or the override), never the queue URL's host.
func (s *Sender) sendSQS(ctx context.Context, log *dialLog, t connectorspec.SQSTarget, payload []byte, idempotencyKey string) error {
	cfg, tr := s.awsConfig(log, t.AWSTarget)
	defer tr.CloseIdleConnections()
	in := &sqs.SendMessageInput{QueueUrl: aws.String(t.QueueURL), MessageBody: aws.String(string(payload))}
	if idempotencyKey != "" {
		in.MessageAttributes = map[string]sqstypes.MessageAttributeValue{
			"idempotency_key": {DataType: aws.String("String"), StringValue: aws.String(idempotencyKey)},
		}
	}
	_, err := sqs.NewFromConfig(cfg).SendMessage(ctx, in)
	return err
}

// Keep the connector send site in the command delivery sink inventory.
// The shared transport owns the cap and the dialer records this send's refusals.
type bodyCap struct{ next http.RoundTripper }

func (b bodyCap) RoundTrip(r *http.Request) (*http.Response, error) {
	return b.next.RoundTrip(r)
}
