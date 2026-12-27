// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-notification-management/model"
)

// reportInterval is how often due board reports are looked for. A schedule names a minute.
const reportInterval = time.Minute

// reportLockName names the pass's advisory lock. A later release has to keep it.
const reportLockName = "notification-management-board-reports"

// NewReportScheduler sends due board reports (Preview), one at a time and in one replica at a time.
//
// 🔴 ALARMS DO NOT WAIT FOR IT. It is a loop of its own, and shares no worker, queue or claim with
// alarm delivery. What the lock decides is only that replicas do not do the same work; that no mail
// is sent twice rests on the rows (model.BoardReportRunner).
func NewReportScheduler(ms *core.Microservice, api *model.Api) *core.PeriodicTask {
	runner := model.NewBoardReportRunner(api)
	return core.NewPeriodicTask(ms.FunctionalArea, "report-scheduler", reportInterval, func(ctx context.Context) error {
		return api.RDB.SingletonPass(ctx, reportLockName, func() error { return runner.Run(ctx) })
	}, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("report_scheduler"))
}
