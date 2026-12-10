// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { OnboardingBanner } from "@/common/banners/OnboardingBanner";

import { DOC_LINKS } from "@/utils/docs";

export function UsersBanner() {
    return (
        <OnboardingBanner
            storageKey="sam-users-and-system-users-onboarding-dismissed"
            header="Manage who and what can access Agent Mesh."
            description="Assign roles to users to control what they can see and do. Service accounts are the identities that entrypoints and automated processes run as, with the scopes of their roles. Roles are collections of scopes you define on the Roles tab."
            learnMoreText="Learn more about user management"
            learnMoreUrl={DOC_LINKS.userManagementUsers}
        />
    );
}
