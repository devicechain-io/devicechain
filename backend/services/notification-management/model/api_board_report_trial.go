// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	// MaxBoardReportTests is how many tests of one report are sent in an hour.
	MaxBoardReportTests   = 5
	boardReportTestWindow = time.Hour
	// boardReportTestTimeout bounds reading and sending one test. The owner is waiting for it, and
	// it is well inside the life of the token the board is read with.
	boardReportTestTimeout = 90 * time.Second
)

// BoardReportTest is what a test did.
type BoardReportTest struct {
	SentTo string
	// Withheld are the people on the list who would get nothing now, because they are not
	// currently members who see the whole tenant. Nil when the caller may not see who is a member.
	Withheld []string
}

// TestBoardReport sends the report now, to its owner alone. Only the owner may ask: it is read
// with their rights, so anybody else would be shown what somebody else may see.
//
// The owner's standing is asked for twice: to read the board, and again when the mail is ready,
// because reading takes time and nothing is sent on an answer from before it.
func (api *Api) TestBoardReport(ctx context.Context, token string) (*BoardReportTest, error) {
	caller, claims, err := changing(ctx)
	if err != nil {
		return nil, err
	}
	policy := api.BoardReports
	if policy == nil || !policy.Tenants[caller.tenant] {
		return nil, ErrBoardReportsDisabled
	}
	report, err := api.findBoardReport(ctx, token)
	if err != nil {
		return nil, err
	}
	if report == nil || !caller.manages(report) {
		return nil, gorm.ErrRecordNotFound
	}
	if report.Owner != caller.email {
		return nil, invalidReport("only the report's owner can send a test, because it shows what they may see")
	}
	if err := api.countReportTest(ctx, report); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, boardReportTestTimeout)
	defer cancel()
	read, err := policy.Permissions.Token(ctx, caller.tenant, report.Permission, nil)
	if err != nil {
		return nil, err
	}
	if read.Refusal != "" {
		return nil, ownerRefused(read.Refusal)
	}
	email, err := policy.Sender.Compose(ctx, report, read.Token, ReportOccasion{End: time.Now(), Test: true, AttachCSV: report.AttachCSV()})
	if err != nil {
		return nil, err
	}

	current, err := api.findBoardReport(ctx, token)
	if err != nil {
		return nil, err
	}
	if current == nil || current.ID != report.ID || current.Permission != report.Permission || current.Channel == nil {
		return nil, ErrBoardReportMoved
	}
	var listed []string
	for _, r := range current.Recipients {
		if r.StoppedAt == nil {
			listed = append(listed, r.Email)
		}
	}
	now, err := policy.Permissions.Token(ctx, caller.tenant, current.Permission, listed)
	if err != nil {
		return nil, err
	}
	if now.Refusal != "" {
		return nil, ownerRefused(now.Refusal)
	}
	if err := policy.Sender.Mail(ctx, current.Channel, caller.email, email); err != nil {
		var refusal *integrity.Refusal
		if errors.As(err, &refusal) {
			return nil, err // ours: it says what is wrong with the channel
		}
		// A server's own words can name hosts and accounts, which the owner may not be allowed to see.
		log.Warn().Err(err).Str("channel", current.Channel.Token).Msg("A test of a board report could not be sent.")
		return nil, invalidReport("the report could not be handed to the mail server; ask somebody who manages notification channels to check the channel")
	}
	out := &BoardReportTest{SentTo: caller.email}
	if claims.HasAuthority(auth.MemberRead) {
		out.Withheld = slices.DeleteFunc(slices.Clone(listed), func(email string) bool { return slices.Contains(now.Recipients, email) })
		if out.Withheld == nil {
			out.Withheld = []string{}
		}
	}
	return out, nil
}

// countReportTest takes one of the hour's tests, or refuses. It is taken before anything is read,
// and not given back when the test fails.
func (api *Api) countReportTest(ctx context.Context, report *BoardReport) error {
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := rdb.LockPinned[BoardReport](tx.Where("token = ?", report.Token), report.ID, "UPDATE")
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		started, count := row.TestWindow, row.TestCount
		if started == nil || now.Sub(*started) >= boardReportTestWindow {
			started, count = &now, 0
		}
		if count >= MaxBoardReportTests {
			return invalidReport("a report can be tested %d times an hour; try again later", MaxBoardReportTests)
		}
		return tx.Model(row).UpdateColumns(map[string]any{"test_window": started.UTC(), "test_count": count + 1}).Error
	})
}

// ownerRefused says why user-management gives no token for a report's owner.
func ownerRefused(reason boardreport.Refusal) error {
	switch reason {
	case boardreport.RefusalNotEnabled:
		return ErrBoardReportsDisabled
	case boardreport.RefusalRights:
		return auth.ErrForbidden
	case boardreport.RefusalExpired:
		return invalidReport("the owner's agreement has ended; save the report again to renew it")
	case boardreport.RefusalSignIn:
		return invalidReport("the owner's sign-in changed after the report was saved; save it again")
	case boardreport.RefusalScope:
		return invalidReport("what the owner may see changed after the report was saved; save it again")
	case boardreport.RefusalNotFound, boardreport.RefusalRevoked:
		return invalidReport("the owner's agreement no longer exists; save the report again")
	}
	return invalidReport("the report cannot be read with its owner's rights (%s)", reason)
}
