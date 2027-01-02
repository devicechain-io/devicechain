// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/devicechain-io/dc-microservice/egress"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/devicechain-io/dc-notification-management/model"
)

var (
	// errSMSRejected: the provider answered and did not take the message.
	errSMSRejected = errors.New("the text message provider refused the message")
	// errSMSUnconfirmed: the provider may or may not have taken the message. Sending it again could
	// text the person twice, so nothing does.
	errSMSUnconfirmed = errors.New("the text message provider did not confirm the message")
)

// smsAdapter submits one text message through the Twilio Messages API: a form of From, To and Body
// with the account's Basic credentials, and nothing that asks the provider to rewrite the text.
//
// It is called at most once for one step of one alarm (see PolicyNotifier.deliverSMS), so what it
// returns has to say whether the message may have gone: nil is an acceptance, and an error is either
// errSMSUnconfirmed or proof that the provider did not take it. net/http repeats a POST by itself
// only when nothing of it was written. This request must therefore never carry an Idempotency-Key
// header, which would allow more.
//
// Errors have fixed texts. A transport error quotes the URL, which names the account, and a
// provider's answer quotes the number.
type smsAdapter struct {
	client *http.Client
}

// Deliver sends msg to the number in secret, which is the channel's sealed model.SMSCredential.
func (a *smsAdapter) Deliver(ctx context.Context, channel *model.NotificationChannel, secret string,
	recipients []string, msg *RenderedNotification) error {
	if len(recipients) > 0 {
		return fmt.Errorf("sms channel %q: %w: its recipient belongs to the channel, not to a policy rule",
			channel.Token, httpsink.ErrAuthRefused)
	}
	cred, err := model.OpenSMSCredential(secret)
	if err != nil {
		return fmt.Errorf("sms channel %q: %w: %w", channel.Token, httpsink.ErrAuthRefused, err)
	}
	cfg, err := model.ParseSMSConfig(channel.Token, dcgraphql.MetadataStr(channel.Config))
	if err != nil {
		return fmt.Errorf("%w: %w", errSMSRejected, err)
	}
	text, err := renderSMS(cfg.Locale, msg.Alarm)
	if err != nil {
		return fmt.Errorf("%w: %w", errSMSRejected, err)
	}
	err = httpsink.Send(ctx, a.client, httpsink.Request{
		URL:          cred.Origin + "/2010-04-01/Accounts/" + cred.AccountID + "/Messages.json",
		ContentType:  "application/x-www-form-urlencoded",
		Body:         []byte(url.Values{"From": {cred.From}, "To": {cred.To}, "Body": {text}}.Encode()),
		Auth:         httpsink.Auth{Mode: httpsink.AuthHeader, Header: "Authorization", Scheme: "Basic"},
		Secret:       base64.StdEncoding.EncodeToString([]byte(cred.AccountID + ":" + cred.AuthToken)),
		SuppressBody: true,
	})
	var answer *httpsink.StatusError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, egress.ErrBlocked):
		return fmt.Errorf("sms channel %q: %w", channel.Token, egress.ErrBlocked)
	case errors.As(err, &answer) && answer.Code < 500 && answer.Code != http.StatusRequestTimeout:
		return fmt.Errorf("sms channel %q: %w (status %d)", channel.Token, errSMSRejected, answer.Code)
	}
	return fmt.Errorf("sms channel %q: %w", channel.Token, errSMSUnconfirmed)
}
