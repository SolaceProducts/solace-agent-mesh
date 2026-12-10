// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { OnboardingBanner } from "@/common/banners/OnboardingBanner";

import { DOC_LINKS } from "@/utils/docs";

import { useIsServiceAccountsEnabled } from "@/hooks";

import { UserKindToggle } from "./UserKindToggle";
import { UserListPage } from "./UserListPage";
import { UsersBanner } from "./UsersBanner";

export function UsersPage() {
    const systemUsersEnabled = useIsServiceAccountsEnabled();
    return (
        <UserListPage
            title={systemUsersEnabled ? "User Accounts" : "Users"}
            kind={systemUsersEnabled ? "people" : "all"}
            searchPlaceholder="Filter by name or email"
            searchTestId="userEmailSearch"
            emptyDescription="Users come from your identity provider. After they sign in, they appear here, where you can assign roles to control what they can see and do."
            toggle={systemUsersEnabled ? <UserKindToggle /> : undefined}
            banner={
                systemUsersEnabled ? (
                    <UsersBanner />
                ) : (
                    <OnboardingBanner
                        storageKey="sam-users-onboarding-dismissed"
                        header="Manage access from one place."
                        description="Assign roles to users to control what they can see and do across Solace Agent Mesh. Roles are collections of scopes you define on the Roles tab."
                        learnMoreText="Learn more about user management"
                        learnMoreUrl={DOC_LINKS.userManagementUsers}
                    />
                )
            }
        />
    );
}
