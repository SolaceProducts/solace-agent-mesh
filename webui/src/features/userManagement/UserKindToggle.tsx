// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useLocation, useNavigate } from "react-router-dom";

import { useUsers } from "@/api/rbac";

import { Tabs, TabsList, TabsTrigger } from "@/ui/tabs";

import type { UserProvisionedVia } from "@/types";

import { USER_MANAGEMENT_ROUTES } from "./routes";
import { PEOPLE, SYSTEM } from "./utils";

function useKindCount(provisionedVia: readonly UserProvisionedVia[]): number | undefined {
    const { data } = useUsers({ pageNumber: 1, pageSize: 1, provisionedVia });
    return data?.meta.pagination.count;
}

function withCount(label: string, count: number | undefined) {
    return count === undefined ? label : `${label} (${count})`;
}

export function UserKindToggle() {
    const navigate = useNavigate();
    const { pathname } = useLocation();
    const peopleCount = useKindCount(PEOPLE);
    const systemCount = useKindCount(SYSTEM);
    const value = pathname.startsWith(USER_MANAGEMENT_ROUTES.systemUsers) ? USER_MANAGEMENT_ROUTES.systemUsers : USER_MANAGEMENT_ROUTES.users;
    const peopleLabel = withCount("User Accounts", peopleCount);
    const systemLabel = withCount("Service Accounts", systemCount);

    return (
        <Tabs value={value} onValueChange={navigate}>
            <TabsList aria-label="Account type">
                <TabsTrigger value={USER_MANAGEMENT_ROUTES.users} aria-label={peopleLabel} data-testid="usersToggle">
                    {peopleLabel}
                </TabsTrigger>
                <TabsTrigger value={USER_MANAGEMENT_ROUTES.systemUsers} aria-label={systemLabel} data-testid="systemUsersToggle">
                    {systemLabel}
                </TabsTrigger>
            </TabsList>
        </Tabs>
    );
}
