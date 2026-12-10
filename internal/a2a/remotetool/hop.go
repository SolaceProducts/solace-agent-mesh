// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remotetool

import (
	"maps"
	"strconv"
	"time"
)

const (
	PropDeadlineUnixMs = "deadlineUnixMs"
	PropHopCount       = "strHopCount"
	PropHopQueue       = "strHopQueue"

	MaxHops = 50
)

func HopCount(props map[string]string) int {
	n, err := strconv.Atoi(props[PropHopCount])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func HoppedOnAnotherQueue(props map[string]string, queue string) bool {
	from := props[PropHopQueue]
	return from != "" && from != queue
}

func Deadline(props map[string]string) (time.Time, bool) {
	ms, err := strconv.ParseInt(props[PropDeadlineUnixMs], 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(ms), true
}

func HopProperties(props map[string]string, queue string, deadline time.Time) map[string]string {
	out := maps.Clone(props)
	if out == nil {
		out = make(map[string]string, 3)
	}
	out[PropHopCount] = strconv.Itoa(HopCount(props) + 1)
	out[PropHopQueue] = queue
	out[PropDeadlineUnixMs] = strconv.FormatInt(deadline.UnixMilli(), 10)
	return out
}
