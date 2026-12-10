// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (Project) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `Project is a named collection of instructions and files that sessions can start from.`,
		Fields: map[string]apidoc.Field{
			"ID":             {Doc: `ID is the project's UUID.`},
			"Type":           {Doc: `Type is always "project".`},
			"Name":           {Doc: `Name is the project's name. Creating or renaming a project to a name its owner already uses fails with 409; importing does not check.`},
			"Description":    {Doc: `Description says what the project is for. Null when it has none.`},
			"SystemPrompt":   {Doc: `SystemPrompt is the instructions added to the first message of every session started in the project. Null when there are none.`},
			"DefaultAgentID": {Doc: `DefaultAgentID is the name of the agent new sessions in the project talk to. Null when none is chosen.`},
			"ArtifactCount":  {Doc: `ArtifactCount is the number of files in the project. Null unless the request asked for it with expand=artifactCount, except that a single project always carries it.`},
			"IsPinned":       {Doc: `IsPinned is true when the owner pinned the project.`},
			"CreatedBy":      {Doc: `CreatedBy identifies the user who owns the project.`},
			"CreatedTime":    {Doc: `CreatedTime is when the project was created.`},
			"UpdatedTime":    {Doc: `UpdatedTime is when the project last changed. Null when it never has.`},
		},
	}
}

func (ListProjectsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListProjectsRequest selects a page of the projects the caller owns or that are shared with the caller.`,
		Fields: map[string]apidoc.Field{
			"Page":   {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"Expand": {Doc: `Expand is artifactCount to fill each project's artifactCount, which costs a count per project.`},
		},
	}
}

func (CreateProjectRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateProjectRequest creates a project.`,
		Fields: map[string]apidoc.Field{
			"Name":           {Doc: `Name is the project's name, 1 to 255 characters and unique among the caller's projects. Another project with the name fails with 409.`},
			"Description":    {Doc: `Description says what the project is for.`},
			"SystemPrompt":   {Doc: `SystemPrompt is the instructions added to the first message of every session started in the project.`},
			"DefaultAgentID": {Doc: `DefaultAgentID is the name of the agent new sessions in the project talk to.`},
		},
	}
}

func (UpdateProjectRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateProjectRequest changes only the fields it includes.`,
		Fields: map[string]apidoc.Field{
			"ID":             {Doc: `ID is the project's UUID.`},
			"Name":           {Doc: `Name is the project's new name. Leave it out to keep it. Null or an empty string fails with 422, and another of the caller's projects with the name fails with 409.`},
			"Description":    {Doc: `Description is the project's new description. Leave it out to keep it, or send null to clear it.`},
			"SystemPrompt":   {Doc: `SystemPrompt is the project's new instructions. Leave it out to keep them, or send null to clear them.`},
			"DefaultAgentID": {Doc: `DefaultAgentID is the agent new sessions talk to from now on. Leave it out to keep it, or send null to clear it.`},
		},
	}
}

func (ProjectPinRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ProjectPinRequest pins a project or unpins it.`,
		Fields: map[string]apidoc.Field{
			"ID":       {Doc: `ID is the project's UUID.`},
			"IsPinned": {Doc: `IsPinned is true to pin the project and false to unpin it.`},
		},
	}
}

func (ImportProjectRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ImportProjectRequest creates a project from an archive that GET /projects/{id}/export produced.`,
		Fields: map[string]apidoc.Field{
			"File":       {Doc: `File is the archive, sent as the file part of a multipart/form-data body. Archives from earlier releases, whose project.json has version 1.0, are accepted too.`},
			"CustomName": {Doc: `CustomName names the new project in place of the name the archive holds, sent as a part of the body.`},
			"Token":      {Doc: `Token is the caller's bearer token, which the import forwards when it converts PDFs.`},
		},
	}
}

func (ProjectArtifactsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ProjectArtifactsRequest selects a page of the files a project holds.`,
		Fields: map[string]apidoc.Field{
			"ID":   {Doc: `ID is the project's UUID.`},
			"Page": {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
		},
	}
}

func (AddProjectArtifactRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `AddProjectArtifactRequest adds a file to a project.`,
		Fields: map[string]apidoc.Field{
			"ID":          {Doc: `ID is the project's UUID.`},
			"File":        {Doc: `File is the file, sent as the file part of a multipart/form-data body. A file with the name of one the project holds becomes its next version.`},
			"Description": {Doc: `Description says what the file holds, sent as a part of the body.`},
			"Token":       {Doc: `Token is the caller's bearer token, which the index rebuild forwards when it converts PDFs.`},
		},
	}
}

func (ProjectArtifactRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ProjectArtifactRequest addresses a file in a project by its name.`,
		Fields: map[string]apidoc.Field{
			"ProjectID": {Doc: `ProjectID is the project's UUID.`},
			"Filename":  {Doc: `Filename is the file's name, as its id.`},
			"Token":     {Doc: `Token is the caller's bearer token, which the index rebuild forwards when it converts PDFs.`},
		},
	}
}

func (UpdateProjectArtifactRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateProjectArtifactRequest changes the description of a file in a project.`,
		Fields: map[string]apidoc.Field{
			"ProjectID":   {Doc: `ProjectID is the project's UUID.`},
			"Filename":    {Doc: `Filename is the file's name, as its id.`},
			"Description": {Doc: `Description is the file's new description. Leave it out to keep it.`},
		},
	}
}
