// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-notification-management/model"
)

// ReportMailer sends a board report through a tenant's own SMTP channel, with the same egress
// guard and stored secret as an alarm. It shares no queue or worker with alarms.
type ReportMailer struct {
	api      *model.Api
	timeout  time.Duration
	transmit func(ctx context.Context, channel string, cfg *model.SMTPConfig, secret string, recipients []string, message []byte) error
}

// NewReportMailer sends within timeout for each message.
func NewReportMailer(api *model.Api, guard *egress.Guard, timeout time.Duration) *ReportMailer {
	return &ReportMailer{api: api, timeout: timeout, transmit: (&smtpAdapter{guard: guard}).transmit}
}

// Mail sends one message to one person, so nobody on a report's list sees another's address. The
// channel is read again here: one that was switched off, or no longer encrypts its connection,
// since the report was saved sends nothing.
func (m *ReportMailer) Mail(ctx context.Context, channel *model.NotificationChannel, to string, email model.ReportEmail) error {
	rctx, cancel := context.WithTimeout(ctx, secretResolveTimeout)
	current, secret, err := m.api.ResolveDeliveryChannel(rctx, channel)
	cancel()
	if err != nil {
		return err
	}
	if err := model.ReportChannelUsable(current); err != nil {
		return err
	}
	cfg, err := model.ParseSMTPConfig(current.Token, dcgraphql.MetadataStr(current.Config))
	if err != nil {
		return err
	}
	if err := ensureHeaderSafe(cfg.From, []string{to}, &RenderedNotification{Subject: email.Subject}); err != nil {
		return err
	}
	message, err := buildReportEmail(cfg.From, to, email)
	if err != nil {
		return err
	}
	sctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	return m.transmit(sctx, current.Token, cfg, string(secret), []string{to}, message)
}

// buildReportEmail writes the message: the same report as text and as HTML.
func buildReportEmail(from, to string, email model.ReportEmail) ([]byte, error) {
	const maxMessageBytes = 10 << 20
	raw, err := encodeReportEmail(from, to, email)
	if err != nil || len(email.CSV) == 0 || len(raw) <= maxMessageBytes {
		return raw, err
	}

	// Headers vary by recipient. Drop the entire set before SMTP, on this copy only.
	email.OmitCSV("the email would exceed 10 MiB")
	raw, err = encodeReportEmail(from, to, email)
	if err == nil && len(raw) > maxMessageBytes {
		return nil, fmt.Errorf("report email exceeds 10 MiB even without CSV")
	}
	return raw, err
}

func encodeReportEmail(from, to string, email model.ReportEmail) ([]byte, error) {
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	for _, part := range []struct{ kind, content string }{{"text/plain", email.Text}, {"text/html", email.HTML}} {
		w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {part.kind + "; charset=UTF-8"},
			"Content-Transfer-Encoding": {"quoted-printable"}})
		if err != nil {
			return nil, err
		}
		// Quoted-printable keeps every line short enough for SMTP, however long the report's are.
		qp := quotedprintable.NewWriter(w)
		if _, err := qp.Write([]byte(part.content)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	kind := "multipart/alternative; boundary=" + parts.Boundary()
	if len(email.PDF) > 0 || len(email.CSV) > 0 {
		var err error
		if kind, body, err = attachReportFiles(kind, body.Bytes(), email); err != nil {
			return nil, err
		}
	}
	id := email.MessageID
	if id == "" {
		id = newMessageID()
	}
	if id == "" {
		return nil, fmt.Errorf("no message id could be made")
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "From: %s\r\nTo: %s\r\n", from, to)
	fmt.Fprintf(&out, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", email.Subject))
	fmt.Fprintf(&out, "Date: %s\r\n", time.Now().UTC().Format(time.RFC1123Z))
	fmt.Fprintf(&out, "Message-ID: <%s@%s>\r\n", id, from[strings.LastIndex(from, "@")+1:])
	// An out-of-office reply to a report would go to the channel's sender.
	out.WriteString("Auto-Submitted: auto-generated\r\nMIME-Version: 1.0\r\n")
	fmt.Fprintf(&out, "Content-Type: %s\r\n\r\n", kind)
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// attachReportFiles puts the alternative bodies first, then the PDF and CSV files.
func attachReportFiles(kind string, message []byte, email model.ReportEmail) (string, bytes.Buffer, error) {
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}})
	if err != nil {
		return "", body, err
	}
	if _, err := w.Write(message); err != nil {
		return "", body, err
	}
	if len(email.PDF) > 0 {
		if err := writeReportFile(parts, "application/pdf", email.PDFName, email.PDF); err != nil {
			return "", body, err
		}
	}
	for _, file := range email.CSV {
		if err := writeReportFile(parts, "text/csv; charset=utf-8", file.Name, file.Data); err != nil {
			return "", body, err
		}
	}
	// Closed before body is returned: closing writes the last boundary into it.
	if err := parts.Close(); err != nil {
		return "", body, err
	}
	return "multipart/mixed; boundary=" + parts.Boundary(), body, nil
}

func writeReportFile(parts *multipart.Writer, kind, name string, data []byte) error {
	w, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {kind}, "Content-Transfer-Encoding": {"base64"},
		"Content-Disposition": {mime.FormatMediaType("attachment", map[string]string{"filename": name})}})
	if err != nil {
		return err
	}
	const perLine = 57 // bytes, which make 76 characters
	for chunk := range slices.Chunk(data, perLine) {
		if _, err := fmt.Fprintf(w, "%s\r\n", base64.StdEncoding.EncodeToString(chunk)); err != nil {
			return err
		}
	}
	return nil
}
