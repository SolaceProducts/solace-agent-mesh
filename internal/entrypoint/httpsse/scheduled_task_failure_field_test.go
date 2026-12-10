// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/SolaceProducts/solace-agent-mesh/internal/scheduler"
)

func TestScheduleFailureFieldBlamesTheRightField(t *testing.T) {
	tzErr := scheduler.ValidateExpression(scheduler.ScheduleTypeCron, "* * * * *", "Not/AZone")
	assert.Equal(t, "timezone", scheduleFailureField(tzErr))

	cronErr := scheduler.ValidateExpression(scheduler.ScheduleTypeCron, "invalid timezone", "UTC")
	assert.Equal(t, "scheduleExpression", scheduleFailureField(cronErr))
}
