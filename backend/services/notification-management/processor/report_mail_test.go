// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/egress"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-notification-management/model"
	"github.com/stretchr/testify/require"
)

func TestReportEmailCarriesBothForms(t *testing.T) {
	long := strings.Repeat("x", 3000) + " é"
	raw, err := buildReportEmail("reports@x.io", "eva@xn--bcher-kva.example", model.ReportEmail{Subject: "Prüfung", Text: long, HTML: "<p>" + long + "</p>"})
	require.NoError(t, err)
	for _, l := range strings.Split(string(raw), "\r\n") {
		require.LessOrEqual(t, len(l), 998, "SMTP's longest line")
		require.NotContains(t, l, "\n")
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	require.NoError(t, err)
	require.Equal(t, "eva@xn--bcher-kva.example", msg.Header.Get("To"))
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	require.NoError(t, err)
	require.Equal(t, "Prüfung", subject)
	require.Regexp(t, `^<msg_[0-9a-f]{32}@x\.io>$`, msg.Header.Get("Message-ID"))
	require.Equal(t, "auto-generated", msg.Header.Get("Auto-Submitted"))
	again, err := buildReportEmail("reports@x.io", "eva@x.io", model.ReportEmail{MessageID: "report-1"})
	require.NoError(t, err)
	require.Contains(t, string(again), "Message-ID: <report-1@x.io>\r\n")
	kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", kind)
	parts := multipart.NewReader(msg.Body, params["boundary"])
	for _, want := range []struct{ kind, body string }{{"text/plain; charset=UTF-8", long}, {"text/html; charset=UTF-8", "<p>" + long + "</p>"}} {
		part, err := parts.NextRawPart()
		require.NoError(t, err)
		require.Equal(t, want.kind, part.Header.Get("Content-Type"))
		body, err := io.ReadAll(quotedprintable.NewReader(part))
		require.NoError(t, err)
		require.Equal(t, want.body, string(body))
	}
	_, err = parts.NextRawPart()
	require.ErrorIs(t, err, io.EOF)
}

func TestReportEmailAttachesThePDF(t *testing.T) {
	pdf := bytes.Repeat([]byte("%PDF \x00\xff\r\n"), 5000)
	raw, err := buildReportEmail("reports@x.io", "eva@x.io", model.ReportEmail{Subject: "s", Text: "text", HTML: "<p>html</p>", PDF: pdf, PDFName: "board-report-2027-06-07.pdf"})
	require.NoError(t, err)
	for _, l := range strings.Split(string(raw), "\r\n") {
		require.LessOrEqual(t, len(l), 78+len("Content-Type: multipart/alternative; boundary="))
		require.NotContains(t, l, "\n")
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	require.NoError(t, err)
	kind, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/mixed", kind)
	parts := multipart.NewReader(msg.Body, params["boundary"])

	message, err := parts.NextPart()
	require.NoError(t, err)
	kind, params, err = mime.ParseMediaType(message.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", kind)
	forms := multipart.NewReader(message, params["boundary"])
	for _, want := range []string{"text", "<p>html</p>"} {
		form, err := forms.NextPart()
		require.NoError(t, err)
		body, err := io.ReadAll(form)
		require.NoError(t, err)
		require.Equal(t, want, string(body))
	}

	file, err := parts.NextPart()
	require.NoError(t, err)
	require.Equal(t, "application/pdf", file.Header.Get("Content-Type"))
	require.Equal(t, "board-report-2027-06-07.pdf", file.FileName())
	got, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, file))
	require.NoError(t, err)
	require.Equal(t, pdf, got)
	_, err = parts.NextPart()
	require.ErrorIs(t, err, io.EOF)
}

// smtpServer answers one conversation. It says finished to a whole message, or closes the
// connection when finished is empty, and hands over what it was told.
func smtpServer(t *testing.T, finished string) (*smtpAdapter, *model.SMTPConfig, <-chan []string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	got := make(chan []string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		in := bufio.NewReader(conn)
		say := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
		var lines []string
		defer func() { got <- lines }()
		say("220 test")
		data := false
		for {
			l, err := in.ReadString('\n')
			if err != nil {
				return
			}
			l = strings.TrimSuffix(l, "\r\n")
			lines = append(lines, l)
			switch {
			case data && l == "." && finished == "":
				return
			case data && l == ".":
				data = false
				say(finished)
			case data:
			case l == "DATA":
				data = true
				say("354 go")
			case l == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	host, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	n, err := strconv.Atoi(port)
	require.NoError(t, err)
	return &smtpAdapter{guard: egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})},
		&model.SMTPConfig{Host: host, Port: n, From: "reports@x.io", Security: smtpSecurityNone}, got
}

// One whole conversation: the message arrives as it was built, for the one person it is for.
func TestTransmitHandsTheMessageOver(t *testing.T) {
	a, cfg, got := smtpServer(t, "250 ok")
	require.NoError(t, a.transmit(t.Context(), "mail", cfg, "", []string{"eva@x.io"}, []byte("Subject: s\r\n\r\nbody")))
	lines := <-got
	require.Contains(t, lines, "RCPT TO:<eva@x.io>")
	require.Contains(t, lines, "Subject: s")
	require.Contains(t, lines, "body")
	require.Equal(t, 1, strings.Count(strings.Join(lines, "\n"), "RCPT TO:"))
}

// Only a message handed over whole and never answered may have been taken. A server's own no, and
// anything before the message, are certain.
func TestTransmitTellsARefusalFromSilence(t *testing.T) {
	send := func(a *smtpAdapter, cfg *model.SMTPConfig) error {
		return a.transmit(t.Context(), "mail", cfg, "", []string{"eva@x.io"}, []byte("Subject: s\r\n\r\nbody"))
	}
	a, cfg, _ := smtpServer(t, "")
	err := send(a, cfg)
	require.ErrorIs(t, err, model.ErrMailUnconfirmed)
	require.ErrorIs(t, err, io.EOF, "the cause is kept")
	a, cfg, _ = smtpServer(t, "451 try later")
	err = send(a, cfg)
	require.ErrorContains(t, err, "try later")
	require.NotErrorIs(t, err, model.ErrMailUnconfirmed)
	cfg.Host = "192.0.2.1" // not allowed by the guard
	err = send(a, cfg)
	require.Error(t, err)
	require.NotErrorIs(t, err, model.ErrMailUnconfirmed)
}

// The channel is judged as it is when the message leaves, not as it was when the report was saved.
func TestReportMailReadsTheChannelAgain(t *testing.T) {
	clock := insideQuiet
	n, api, _, ctx := quietFixture(t, "", "", "", &clock)
	recordPairs(t, n) // gives the api a real secret store
	planned, err := api.NotificationChannelsByToken(ctx, []string{"smtp-1"})
	require.NoError(t, err)
	require.Len(t, planned, 1)
	var sent [][]string
	m := NewReportMailer(api, nil, time.Second)
	m.transmit = func(_ context.Context, _ string, _ *model.SMTPConfig, _ string, to []string, message []byte) error {
		sent = append(sent, to)
		require.Contains(t, string(message), "To: "+to[0]+"\r\n")
		return nil
	}
	send := func() error {
		return m.Mail(ctx, planned[0], "eva@x.io", model.ReportEmail{Subject: "s", Text: "t", HTML: "h"})
	}
	change := func(r *model.NotificationChannelUpdateRequest) {
		_, err := api.UpdateNotificationChannel(ctx, "smtp-1", r)
		require.NoError(t, err)
	}
	require.NoError(t, send())
	require.Equal(t, [][]string{{"eva@x.io"}}, sent)

	var refusal *integrity.Refusal
	change(&model.NotificationChannelUpdateRequest{Config: dcgraphql.OptionalStringOf(`{"host":"smtp.example.com","from":"a@example.com","security":"none"}`)})
	require.ErrorAs(t, send(), &refusal)
	change(&model.NotificationChannelUpdateRequest{Config: dcgraphql.OptionalStringOf(movedSMTP), Enabled: dcgraphql.OptionalBoolOf(false)})
	require.ErrorAs(t, send(), &refusal)
	require.Len(t, sent, 1)
}
