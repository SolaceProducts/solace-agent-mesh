// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useSessionDetail } from "@/api/sessions";

import type { SessionHeaderSchedule } from "./SessionHeader";

export interface SessionSchedule {
    schedule: SessionHeaderSchedule | null;
    scheduledTaskId: string | null;
    scheduledTaskName: string | null;
}

const NO_SCHEDULE: SessionSchedule = { schedule: null, scheduledTaskId: null, scheduledTaskName: null };

export function useSessionSchedule(sessionId: string | null | undefined): SessionSchedule {
    const { data } = useSessionDetail(sessionId ?? "");
    const scheduledTaskId = data?.scheduledTaskId;
    const scheduledTaskName = data?.scheduledTaskName ?? null;

    return useMemo(() => {
        if (!scheduledTaskId) {
            return NO_SCHEDULE;
        }
        return { schedule: { id: scheduledTaskId, name: scheduledTaskName }, scheduledTaskId, scheduledTaskName };
    }, [scheduledTaskId, scheduledTaskName]);
}
