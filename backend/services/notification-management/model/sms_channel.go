// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ChannelTypeSMS sends an alarm as one text message to one consenting phone number (Preview).
//
// It is deliberately NOT in SupportedChannelTypes and has no entry in the adapter registry yet, so
// no channel of this type can be created and nothing routes to one. A pod that predates this type
// finds no adapter for it either and skips the channel.
const ChannelTypeSMS = "sms"

// The languages a text message is written in.
const (
	SMSLocaleEnglish = "en"
	SMSLocaleSpanish = "es"
	SMSLocaleGerman  = "de"
	SMSLocaleChinese = "zh-CN"
)

// SMSConfig is an SMS channel's public config. It holds nothing but the language: the recipient is
// personal data, so the number lives with the credentials in the secret store.
type SMSConfig struct {
	Locale string `json:"locale"`
}

// ParseSMSConfig decodes an SMS channel's config, defaulting the language to English. An error
// never repeats what was sent: a number put in the wrong place must not come back in a log.
func ParseSMSConfig(token string, config *string) (*SMSConfig, error) {
	cfg := &SMSConfig{}
	if err := strictDecode(token, ChannelTypeSMS, config, cfg); err != nil {
		return nil, fmt.Errorf("sms channel %q config must be a JSON object with no field but locale", token)
	}
	switch cfg.Locale {
	case "":
		cfg.Locale = SMSLocaleEnglish
	case SMSLocaleEnglish, SMSLocaleSpanish, SMSLocaleGerman, SMSLocaleChinese:
	default:
		return nil, fmt.Errorf("sms channel %q locale is not one of %s, %s, %s, %s", token,
			SMSLocaleEnglish, SMSLocaleSpanish, SMSLocaleGerman, SMSLocaleChinese)
	}
	return cfg, nil
}

// SMSCredential is everything an SMS channel keeps secret: the provider account, the two numbers,
// and who recorded that the recipient agreed. Consent is part of it on purpose. What allows a text
// is the very value it is sent with, so removing the secret ends the consent, and there is no state
// in which a number is stored without one.
//
// Printing or marshaling one shows only masked numbers.
type SMSCredential struct {
	AccountID string
	AuthToken string
	From      string
	To        string
	// Origin is the provider address the operator had approved when the credential was saved. The
	// account's token is never sent anywhere else, so a later change of address needs a new save.
	Origin    string
	ConsentBy string
	ConsentAt time.Time
}

// sealedSMS is the stored form, and the only one that carries the values. Its version lets a later
// shape be told apart.
type sealedSMS struct {
	Version   int       `json:"version"`
	AccountID string    `json:"accountId"`
	AuthToken string    `json:"authToken"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Origin    string    `json:"origin"`
	ConsentBy string    `json:"consentBy"`
	ConsentAt time.Time `json:"consentAt"`
}

const sealedSMSVersion = 1

func (c SMSCredential) String() string {
	return fmt.Sprintf("sms credential from %s to %s", MaskPhoneNumber(c.From), MaskPhoneNumber(c.To))
}

// Format makes every verb, %#v and %+v included, print the masked form.
func (c SMSCredential) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte(c.String())) }

// MarshalJSON writes the masked form, for a logger that serializes what it is given.
func (c SMSCredential) MarshalJSON() ([]byte, error) { return json.Marshal(c.String()) }

var (
	// ErrSMSConsent: nobody has recorded that the recipient agreed to alarm texts.
	ErrSMSConsent = errors.New("an sms channel needs the recorded consent of its recipient")
	// ErrSMSSecret: the secret is not one an SMS channel can use. Its text never says what was in it.
	ErrSMSSecret = errors.New("an sms channel's secret must be a JSON object with accountId, authToken, " +
		"from, to and consent")
)

// NewSMSCredential reads the secret a caller sends for an SMS channel. Who agreed it and when are
// the server's to say: actor is the signed-in writer and at the server's time, and a request that
// names either is refused as an unknown field.
func NewSMSCredential(raw, origin, actor string, at time.Time) (*SMSCredential, error) {
	var in struct {
		AccountID string `json:"accountId"`
		AuthToken string `json:"authToken"`
		From      string `json:"from"`
		To        string `json:"to"`
		Consent   bool   `json:"consent"`
	}
	if !decodeSMSSecret(raw, &in) {
		return nil, ErrSMSSecret
	}
	if !in.Consent || strings.TrimSpace(actor) == "" || at.IsZero() {
		return nil, ErrSMSConsent
	}
	c := &SMSCredential{AccountID: in.AccountID, AuthToken: in.AuthToken, From: in.From, To: in.To,
		Origin: origin, ConsentBy: actor, ConsentAt: at.UTC()}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Seal is the value to put in the secret store.
func (c *SMSCredential) Seal() (string, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(sealedSMS{Version: sealedSMSVersion, AccountID: c.AccountID, AuthToken: c.AuthToken,
		From: c.From, To: c.To, Origin: c.Origin, ConsentBy: c.ConsentBy, ConsentAt: c.ConsentAt})
	if err != nil {
		return "", ErrSMSSecret
	}
	return string(raw), nil
}

// OpenSMSCredential reads a stored value and judges it again. A value a pod that predates SMS wrote
// was never checked, and fails here.
func OpenSMSCredential(sealed string) (*SMSCredential, error) {
	var in sealedSMS
	if sealed == "" {
		return nil, ErrSMSConsent
	}
	if !decodeSMSSecret(sealed, &in) || in.Version != sealedSMSVersion {
		return nil, ErrSMSSecret
	}
	c := &SMSCredential{AccountID: in.AccountID, AuthToken: in.AuthToken, From: in.From, To: in.To,
		Origin: in.Origin, ConsentBy: in.ConsentBy, ConsentAt: in.ConsentAt}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// decodeSMSSecret reports only whether raw decoded: a decoder's error can quote its input.
func decodeSMSSecret(raw string, into any) bool {
	if len(raw) > maxSecretLen {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	return dec.Decode(into) == nil && !dec.More()
}

var (
	// The account id becomes a path segment of the provider's URL.
	smsAccountID = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)
	smsAuthToken = regexp.MustCompile(`^[\x21-\x7e]{1,256}$`)
	phoneNumber  = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
)

func (c *SMSCredential) validate() error {
	origin, err := ParseSMSOrigin(c.Origin)
	if err != nil {
		return err
	}
	switch {
	case origin != c.Origin:
		return errSMSOrigin
	case c.ConsentBy == "" || c.ConsentAt.IsZero():
		return ErrSMSConsent
	case !smsAccountID.MatchString(c.AccountID):
		return fmt.Errorf("%w: accountId must be 1 to 64 letters and digits", ErrSMSSecret)
	case !smsAuthToken.MatchString(c.AuthToken):
		return fmt.Errorf("%w: authToken must be 1 to 256 printable characters without spaces", ErrSMSSecret)
	case !phoneNumber.MatchString(c.From):
		return fmt.Errorf("%w: from must be a phone number written as + and 8 to 15 digits", ErrSMSSecret)
	case !phoneNumber.MatchString(c.To):
		return fmt.Errorf("%w: to must be a phone number written as + and 8 to 15 digits", ErrSMSSecret)
	}
	return nil
}

var errSMSOrigin = errors.New("the sms provider address must be https:// and a host, with an optional port and nothing else")

// ParseSMSOrigin checks the provider address an operator approved and returns it in the one
// spelling stored and compared everywhere.
func ParseSMSOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(raw, "#") {
		return "", errSMSOrigin
	}
	return "https://" + strings.ToLower(u.Host), nil
}

// MaskPhoneNumber is the only form of a number that may be shown: its last three digits.
func MaskPhoneNumber(number string) string {
	if !phoneNumber.MatchString(number) {
		return "***"
	}
	return "***" + number[len(number)-3:]
}
