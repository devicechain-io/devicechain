// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bufio"
	"context"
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

// One whole conversation: the message arrives as it was built, for the one person it is for.
func TestTransmitHandsTheMessageOver(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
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
		say("220 test")
		data := false
		for {
			l, err := in.ReadString('\n')
			if err != nil {
				break
			}
			l = strings.TrimSuffix(l, "\r\n")
			lines = append(lines, l)
			switch {
			case data && l == ".":
				data = false
				say("250 ok")
			case data:
			case l == "DATA":
				data = true
				say("354 go")
			case l == "QUIT":
				say("221 bye")
				got <- lines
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
	a := &smtpAdapter{guard: egress.NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")})}
	cfg := &model.SMTPConfig{Host: host, Port: n, From: "reports@x.io", Security: smtpSecurityNone}
	require.NoError(t, a.transmit(t.Context(), "mail", cfg, "", []string{"eva@x.io"}, []byte("Subject: s\r\n\r\nbody")))
	lines := <-got
	require.Contains(t, lines, "RCPT TO:<eva@x.io>")
	require.Contains(t, lines, "Subject: s")
	require.Contains(t, lines, "body")
	require.Equal(t, 1, strings.Count(strings.Join(lines, "\n"), "RCPT TO:"))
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
