// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { Plus } from "lucide-react";

import { Button } from "@/ui/button";

import { SystemUserFormDialog } from "./SystemUserFormDialog";
import { UserKindToggle } from "./UserKindToggle";
import { UserListPage } from "./UserListPage";
import { UsersBanner } from "./UsersBanner";

export function SystemUsersPage() {
    const [createOpen, setCreateOpen] = useState(false);
    return (
        <>
            <UserListPage
                title="Service Accounts"
                kind="serviceAccounts"
                searchPlaceholder="Filter by name"
                searchTestId="systemUserSearch"
                toggle={<UserKindToggle />}
                banner={<UsersBanner />}
                actions={
                    <Button variant="outline" testid="createSystemUser" onClick={() => setCreateOpen(true)}>
                        <Plus />
                        Create Service Account
                    </Button>
                }
            />
            {createOpen && <SystemUserFormDialog open={createOpen} onOpenChange={setCreateOpen} />}
        </>
    );
}
