// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { RoleOrigin, User, UserProvisionedVia } from "@/types";

export const PEOPLE: readonly UserProvisionedVia[] = ["jit", "scim"];
export const SYSTEM: readonly UserProvisionedVia[] = ["system"];

export type UserListKind = "all" | "people" | "serviceAccounts";

export const PROVISIONED_VIA_BY_KIND: Record<UserListKind, readonly UserProvisionedVia[] | undefined> = {
    all: undefined,
    people: PEOPLE,
    serviceAccounts: SYSTEM,
};

export const isSystemUser = (user: Pick<User, "provisionedVia">): boolean => user.provisionedVia === "system";

export const runAsName = (sub: string | undefined): string => (sub ?? "").replace(/^system:/, "");

export const BUILT_IN_SYSTEM_USER_NAMES: ReadonlySet<string> = new Set(["default", "channel", "eval", "evidence"]);

const ORIGIN_LABELS: Record<RoleOrigin, string> = {
    yaml: "System",
    builtin: "Built-in",
    custom: "Custom",
    live_agent: "Live Agent",
};

export const originLabel = (origin: RoleOrigin): string => ORIGIN_LABELS[origin];

export const ROLE_ORIGINS = Object.keys(ORIGIN_LABELS).filter(origin => origin !== "live_agent") as RoleOrigin[];

export function emailLine(displayName: string | undefined, email: string | undefined): string {
    return email && email !== displayName ? email : "";
}
