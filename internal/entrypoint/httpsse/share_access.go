// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const (
	accessReasonAuthRequired   = "authentication_required"
	accessReasonError          = "error"
	accessReasonUserSpecific   = "user_specific"
	accessReasonNotShared      = "not_shared_with_user"
	accessReasonAuthenticated  = "authenticated"
	accessReasonInvalidEmail   = "invalid_email"
	accessReasonDomainMatch    = "domain_match"
	accessReasonDomainMismatch = "domain_mismatch"
)

func (h *shareLinkHandler) checkAccess(ctx context.Context, link *store.SharedLink, userID, userEmail string) (bool, string) {
	if userID == "" {
		return false, accessReasonAuthRequired
	}

	sharedUsers, err := h.linkUserRepo.ListByShareID(ctx, link.ShareID)
	if err != nil {
		return false, accessReasonError
	}
	if isInvited(sharedUsers, userEmail) {
		return true, accessReasonUserSpecific
	}
	if link.GeneralAccessOrDefault() == store.GeneralAccessInvited {
		return false, accessReasonNotShared
	}
	return organizationAccess(link, userEmail)
}

func isInvited(sharedUsers []store.SharedLinkUser, userEmail string) bool {
	if userEmail == "" {
		return false
	}
	for _, u := range sharedUsers {
		if strings.EqualFold(u.UserEmail, userEmail) {
			return true
		}
	}
	return false
}

func organizationAccess(link *store.SharedLink, userEmail string) (bool, string) {
	if link.AllowedDomains == nil || *link.AllowedDomains == "" {
		return true, accessReasonAuthenticated
	}
	if userEmail == "" || !strings.Contains(userEmail, "@") {
		return false, accessReasonInvalidEmail
	}
	userDomain := emailToDomain(userEmail)
	for _, d := range link.GetAllowedDomainsList() {
		if strings.EqualFold(strings.TrimSpace(d), userDomain) {
			return true, accessReasonDomainMatch
		}
	}
	return false, accessReasonDomainMismatch
}
