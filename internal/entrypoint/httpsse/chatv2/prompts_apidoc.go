// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (ListPromptGroupPromptsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListPromptGroupPromptsRequest selects a page of the versions of a prompt group.`,
		Fields: map[string]apidoc.Field{
			"ID":   {Doc: `ID is the prompt group's id.`},
			"Page": {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
		},
	}
}

func (CreatePromptRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreatePromptRequest adds a version to a prompt group.`,
		Fields: map[string]apidoc.Field{
			"ID":         {Doc: `ID is the prompt group's id.`},
			"PromptText": {Doc: `PromptText is the text of the new version, 1 to 10000 characters.`},
		},
	}
}

func (UpdatePromptRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdatePromptRequest replaces the text of one version.`,
		Fields: map[string]apidoc.Field{
			"ID":         {Doc: `ID is the version's id.`},
			"PromptText": {Doc: `PromptText is the new text, 1 to 10000 characters.`},
		},
	}
}
