// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (Prompt) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `Prompt is one version of the text of a prompt group.`,
		Fields: map[string]apidoc.Field{
			"ID":          {Doc: `ID is the version's UUID.`},
			"Type":        {Doc: `Type is always "prompt".`},
			"GroupID":     {Doc: `GroupID is the UUID of the prompt group the version belongs to.`},
			"Version":     {Doc: `Version is the version's number in its group, starting at 1.`},
			"PromptText":  {Doc: `PromptText is the text sent to an agent when the prompt is used.`},
			"UserID":      {Doc: `UserID identifies the user who wrote this version.`},
			"Name":        {Doc: `Name is the group's name when the version was written. Null when none was recorded.`},
			"Description": {Doc: `Description is the group's description when the version was written. Null when there was none.`},
			"Category":    {Doc: `Category is the group's category when the version was written. Null when there was none.`},
			"Command":     {Doc: `Command is the group's chat shortcut when the version was written. Null when there was none.`},
			"CreatedTime": {Doc: `CreatedTime is when the version was created.`},
			"UpdatedTime": {Doc: `UpdatedTime is when the version last changed.`},
		},
	}
}

func (PromptGroup) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptGroup is a named, reusable prompt with versions. Its production prompt is the version users get when they use it.`,
		Fields: map[string]apidoc.Field{
			"ID":               {Doc: `ID is the group's UUID.`},
			"Type":             {Doc: `Type is always "promptGroup".`},
			"Name":             {Doc: `Name is the group's name, 1 to 255 characters.`},
			"Description":      {Doc: `Description says what the prompt is for. Null when it has none.`},
			"Category":         {Doc: `Category files the group under a heading. Null when it has none.`},
			"Command":          {Doc: `Command is the chat shortcut that inserts the prompt, unique among the owner's groups. Null when it has none.`},
			"UserID":           {Doc: `UserID identifies the user who owns the group.`},
			"AuthorName":       {Doc: `AuthorName is the name shown as the prompt's author. Null when none is set.`},
			"ProductionPrompt": {Doc: `ProductionPrompt is the version in use. Null when the group has none.`},
			"IsShared":         {Doc: `IsShared is true when the group has been shared with other users.`},
			"IsPinned":         {Doc: `IsPinned is true when the group is pinned. The pin belongs to the group, so everyone who sees it sees the pin.`},
			"AccessLevel":      {Doc: `AccessLevel is the caller's role: owner, resource_editor or resource_viewer. Null when sharing is not configured.`},
			"CreatedTime":      {Doc: `CreatedTime is when the group was created.`},
			"UpdatedTime":      {Doc: `UpdatedTime is when the group last changed.`},
		},
	}
}

func (ListPromptGroupsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListPromptGroupsRequest selects a page of the prompt groups the caller owns or that are shared with the caller.`,
		Fields: map[string]apidoc.Field{
			"Page":     {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"Category": {Doc: `Category keeps only the groups filed under this category.`},
			"Search":   {Doc: `Search keeps only the groups whose name, description or command contains this text.`},
		},
	}
}

func (CreatePromptGroupRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreatePromptGroupRequest creates a prompt group with its first version.`,
		Fields: map[string]apidoc.Field{
			"Name":          {Doc: `Name is the group's name, 1 to 255 characters.`},
			"Description":   {Doc: `Description says what the prompt is for.`},
			"Category":      {Doc: `Category files the group under a heading.`},
			"Command":       {Doc: `Command is the chat shortcut that inserts the prompt. Another group of the caller with the same command fails with 409.`},
			"InitialPrompt": {Doc: `InitialPrompt is the text of the first version, 1 to 10000 characters.`},
		},
	}
}

func (UpdatePromptGroupRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdatePromptGroupRequest changes only the fields it includes.`,
		Fields: map[string]apidoc.Field{
			"ID":            {Doc: `ID is the group's UUID.`},
			"Name":          {Doc: `Name is the group's new name, 1 to 255 characters. Leave it out to keep it. Null or an empty string fails with 422.`},
			"Description":   {Doc: `Description is the group's new description. Leave it out to keep it, or send null to clear it.`},
			"Category":      {Doc: `Category is the group's new category. Leave it out to keep it, or send null to clear it.`},
			"Command":       {Doc: `Command is the group's new chat shortcut. Leave it out to keep it, or send null to clear it. Only the owner may change it when sharing is configured.`},
			"InitialPrompt": {Doc: `InitialPrompt is the text of a new version, which becomes the production prompt. Leave it out to keep the current one. Null or an empty string fails with 422.`},
		},
	}
}

func (PromptGroupPinRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptGroupPinRequest pins a prompt group or unpins it.`,
		Fields: map[string]apidoc.Field{
			"ID":     {Doc: `ID is the group's UUID.`},
			"Pinned": {Doc: `Pinned is true to pin the group and false to unpin it.`},
		},
	}
}

func (PromptExport) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptExport is the document that GET /promptGroups/{id}/export sends and POST /promptGroups/import reads.`,
		Fields: map[string]apidoc.Field{
			"Version":    {Doc: `Version is the format of the document. Only "1.0" is read.`},
			"ExportedAt": {Doc: `ExportedAt is when the document was made. Import ignores it.`},
			"Prompt":     {Doc: `Prompt is the exported group and the text of its production prompt.`},
		},
	}
}

func (PromptExportBody) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptExportBody holds the settings and the text of an exported prompt.`,
		Fields: map[string]apidoc.Field{
			"Name":        {Doc: `Name is the group's name.`},
			"Description": {Doc: `Description says what the prompt is for. Null when it has none.`},
			"Category":    {Doc: `Category files the group under a heading. Null when it has none.`},
			"Command":     {Doc: `Command is the chat shortcut. Null when it has none.`},
			"PromptText":  {Doc: `PromptText is the text of the production prompt.`},
			"Metadata":    {Doc: `Metadata says where the prompt came from.`},
		},
	}
}

func (PromptExportMetadata) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptExportMetadata records the origin of an exported prompt. Import reads only authorName.`,
		Fields: map[string]apidoc.Field{
			"OriginalVersion":     {Doc: `OriginalVersion is the number of the exported version in its group.`},
			"OriginalCreatedTime": {Doc: `OriginalCreatedTime is when the exported version was created.`},
			"AuthorName":          {Doc: `AuthorName is the name shown as the prompt's author. Null when none is set.`},
		},
	}
}

func (ImportPromptGroupRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ImportPromptGroupRequest creates a prompt group from an export.`,
		Fields: map[string]apidoc.Field{
			"PromptData":       {Doc: `PromptData is the document that GET /promptGroups/{id}/export sent.`},
			"PreserveCommand":  {Doc: `PreserveCommand keeps the exported command when true, which is the default. A command the caller already uses is renamed.`},
			"PreserveCategory": {Doc: `PreserveCategory keeps the exported category when true, which is the default.`},
		},
	}
}

func (PromptImportResult) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PromptImportResult is the group an import created and what the import changed on the way.`,
		Fields: map[string]apidoc.Field{
			"PromptGroup": {Doc: `PromptGroup is the new group.`},
			"Warnings":    {Doc: `Warnings lists what the import cut or renamed. Empty when it changed nothing.`},
		},
	}
}
