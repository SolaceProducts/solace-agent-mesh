// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useAuthContext } from "@/providers/contexts/AuthContext";

const IDENTITY_FIELDS = ["email", "username", "id"] as const;

export function useIsCurrentUser(): (email: string) => boolean {
    const { userInfo } = useAuthContext();
    return useMemo(() => {
        const identities = new Set(
            IDENTITY_FIELDS.map(field => userInfo?.[field])
                .filter((value): value is string => typeof value === "string" && value !== "")
                .map(value => value.toLowerCase())
        );
        return (email: string) => email !== "" && identities.has(email.toLowerCase());
    }, [userInfo]);
}
