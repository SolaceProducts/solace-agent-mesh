// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (PromptGroupShare) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptGroupShare is the access that the owner of a prompt group gave to one user.`,
		Fields: map[string]apidoc.Field{
			"ID":            {Doc: `ID identifies the share.`},
			"Type":          {Doc: `Type is always "promptGroupShare".`},
			"GroupID":       {Doc: `GroupID is the prompt group that is shared.`},
			"UserEmail":     {Doc: `UserEmail is the email of the user the group is shared with, in lowercase.`},
			"AccessLevel":   {Doc: `AccessLevel is resource_editor, who may change the group's prompts, or resource_viewer, who may only read and use them.`},
			"SharedByEmail": {Doc: `SharedByEmail is the email of the owner who shared the group.`},
			"CreatedTime":   {Doc: `CreatedTime is when the group was first shared with the user.`},
			"UpdatedTime":   {Doc: `UpdatedTime is when the share last changed. It equals createdTime until the access level changes.`},
		},
	}
}

func (PromptGroupShareInput) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptGroupShareInput names one user to share a prompt group with and the access to give.`,
		Fields: map[string]apidoc.Field{
			"UserEmail":   {Doc: `UserEmail is the email of the user. It must be an email address, must not be the owner's own, and may appear only once in the request. Case does not matter.`},
			"AccessLevel": {Doc: `AccessLevel is resource_editor or resource_viewer.`},
		},
	}
}

func (ListPromptGroupSharesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListPromptGroupSharesRequest selects a page of the shares of one prompt group.`,
		Fields: map[string]apidoc.Field{
			"ID":   {Doc: `ID is the prompt group, a UUID.`},
			"Page": {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
		},
	}
}

func (CreatePromptGroupSharesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreatePromptGroupSharesRequest shares a prompt group with a batch of users.`,
		Fields: map[string]apidoc.Field{
			"ID":     {Doc: `ID is the prompt group, a UUID.`},
			"Shares": {Doc: `Shares holds 1 to 100 users to share with.`},
		},
	}
}

func (ReplacePromptGroupSharesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ReplacePromptGroupSharesRequest sets the whole set of users a prompt group is shared with.`,
		Fields: map[string]apidoc.Field{
			"ID":     {Doc: `ID is the prompt group, a UUID.`},
			"Shares": {Doc: `Shares holds 0 to 100 users. An empty list revokes every share.`},
		},
	}
}

func (UpdatePromptGroupShareRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdatePromptGroupShareRequest changes the access one user has to a prompt group.`,
		Fields: map[string]apidoc.Field{
			"GroupID":     {Doc: `GroupID is the prompt group, a UUID.`},
			"ID":          {Doc: `ID identifies the share.`},
			"AccessLevel": {Doc: `AccessLevel is resource_editor or resource_viewer.`},
		},
	}
}

func (DeletePromptGroupShareRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `DeletePromptGroupShareRequest names the share to remove.`,
		Fields: map[string]apidoc.Field{
			"GroupID": {Doc: `GroupID is the prompt group, a UUID.`},
			"ID":      {Doc: `ID identifies the share.`},
		},
	}
}
