// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef, useState } from "react";

import type { ShareNotify } from "@/common/share/types";

import type { Notification } from "@/types";

const TOAST_DURATION_MS = 4000;

const withToast = (toast: Notification) => (current: Notification[]) => (current.some(n => n.message === toast.message) ? current : [...current, toast]);
const withoutToast = (id: string) => (current: Notification[]) => current.filter(n => n.id !== id);

export function useStandaloneToasts(): { notifications: Notification[]; notify: ShareNotify } {
    const [notifications, setNotifications] = useState<Notification[]>([]);
    const nextId = useRef(0);
    const timers = useRef<ReturnType<typeof setTimeout>[]>([]);

    useEffect(() => {
        const pending = timers.current;
        return () => pending.forEach(clearTimeout);
    }, []);

    const notify = useCallback<ShareNotify>((message, type = "info") => {
        nextId.current += 1;
        const id = `standalone-toast-${nextId.current}`;
        setNotifications(withToast({ id, message, type }));
        timers.current.push(setTimeout(() => setNotifications(withoutToast(id)), TOAST_DURATION_MS));
    }, []);

    return { notifications, notify };
}
