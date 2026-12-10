// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (MemoryEntry) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `MemoryEntry is one note an agent keeps, about a user, about a project or for every user of an agent.`,
		Fields: map[string]apidoc.Field{
			"ID":           {Doc: `ID is the note's UUID.`},
			"Type":         {Doc: `Type is always "memoryEntry".`},
			"Scope":        {Doc: `Scope is user for a note about one user, project for a note about a project, or agent for knowledge shared with every user of an agent.`},
			"AgentID":      {Doc: `AgentID is the name of the agent the knowledge belongs to. Null unless scope is agent.`},
			"Kind":         {Doc: `Kind is correction, preference, profile, fact or procedure.`},
			"Content":      {Doc: `Content is the note's text.`},
			"Origin":       {Doc: `Origin says where the note came from: user_turn for something the user said, tool_result for something a tool returned, background for a note learned after the conversation, or human_edit for a note a person wrote.`},
			"CreatorType":  {Doc: `CreatorType is human for a note a person wrote and agent for a note an agent wrote. An agent cannot change or forget a note a person wrote.`},
			"ReviewState":  {Doc: `ReviewState is none for a note that needs no review, or pending, approved or rejected for knowledge shared with every user of an agent.`},
			"Version":      {Doc: `Version counts the changes to the note. Send it back when updating the note, so a change made since the note was read fails with 409.`},
			"UseCount":     {Doc: `UseCount is how many times an agent used the note.`},
			"InDigest":     {Doc: `InDigest is true when the agent may put the note in the summary it reads at the start of a session, and offer it while the user talks. A note that came from a tool result is never put there, and neither is knowledge shared with every user of an agent that is still pending or was rejected. The summary has a size budget, so a note that may be put there can still be left out.`},
			"CreatedTime":  {Doc: `CreatedTime is when the note was first saved.`},
			"UpdatedTime":  {Doc: `UpdatedTime is when the note last changed.`},
			"LastUsedTime": {Doc: `LastUsedTime is when an agent last used the note. Null when none has.`},
		},
	}
}

func (MemorySettings) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `MemorySettings is whether agents remember anything about the caller and how much of the memory limits the caller has used.`,
		Fields: map[string]apidoc.Field{
			"Enabled":       {Doc: `Enabled is false while the caller has turned memory off, so agents neither read nor write anything about them.`},
			"ErasedTime":    {Doc: `ErasedTime is when the caller last erased their memory. Null when they never have.`},
			"UsedEntries":   {Doc: `UsedEntries is how many notes the caller holds.`},
			"UsedChars":     {Doc: `UsedChars is how many characters those notes hold in all.`},
			"MaxEntries":    {Doc: `MaxEntries is the most notes the caller may hold.`},
			"MaxTotalChars": {Doc: `MaxTotalChars is the most characters all the caller's notes may hold in all.`},
			"MaxEntryChars": {Doc: `MaxEntryChars is the most characters one note may hold.`},
		},
	}
}

func (MemoryErasure) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `MemoryErasure is what an erasure of the caller's memory deleted.`,
		Fields: map[string]apidoc.Field{
			"Deleted": {Doc: `Deleted is how many notes the erasure deleted.`},
		},
	}
}

func (MemoryAuditEvent) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `MemoryAuditEvent is one change to the caller's memory and who made it.`,
		Fields: map[string]apidoc.Field{
			"ID":           {Doc: `ID is the event's UUID.`},
			"Type":         {Doc: `Type is always "memoryAuditEvent".`},
			"OccurredTime": {Doc: `OccurredTime is when the change happened.`},
			"ActorType":    {Doc: `ActorType is human or agent.`},
			"ActorID":      {Doc: `ActorID identifies who made the change: the user, or the name of the agent.`},
			"Action":       {Doc: `Action says what changed: add, patch, supersede, delete, approve, reject, revoke, erase, disable or enable. Editing a note as a person records supersede for the old note and add for the new one.`},
			"EntryID":      {Doc: `EntryID is the UUID of the note the change touched. Null for a change that touched no single note, such as erasing a memory, turning it off or deleting a project.`},
			"Scope":        {Doc: `Scope is the scope of the note, or of the project whose notes were deleted. Null for a change that touched no note and no project.`},
			"SourceTaskID": {Doc: `SourceTaskID is the UUID of the task whose agent made the change. Null for a change a person made.`},
		},
	}
}

func (ListMemoriesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListMemoriesRequest selects a page of a list of memory notes or memory audit events.`,
		Fields: map[string]apidoc.Field{
			"Page": {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
		},
	}
}

func (ListMemoryReviewsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListMemoryReviewsRequest selects a page of the notes agents propose or a reviewer approved.`,
		Fields: map[string]apidoc.Field{
			"Page":    {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"AgentID": {Doc: `AgentID limits the list to the notes of one agent, by name, and lifts the limits of the combined list, which holds at most 500 proposals and 500 approved notes. Leave it out to list every agent together.`},
		},
	}
}

func (CreateMemoryRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateMemoryRequest adds a note to the caller's memory.`,
		Fields: map[string]apidoc.Field{
			"Kind":    {Doc: `Kind is correction, preference, profile, fact or procedure. Any other value fails with 422.`},
			"Content": {Doc: `Content is the note's text. Text that is empty, too long or holds a credential fails with 422.`},
		},
	}
}

func (UpdateMemoryRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateMemoryRequest replaces the content of one of the caller's notes.`,
		Fields: map[string]apidoc.Field{
			"ID":      {Doc: `ID is the note's UUID.`},
			"Version": {Doc: `Version is the version of the note the caller read. If the note changed since, the request fails with 409.`},
			"Kind":    {Doc: `Kind is the note's new kind. Leave it out to keep the kind it has.`},
			"Content": {Doc: `Content is the note's new text. Text that is empty, too long or holds a credential fails with 422.`},
		},
	}
}

func (DeleteMemoryRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `DeleteMemoryRequest names one of the caller's notes.`,
		Fields: map[string]apidoc.Field{
			"ID": {Doc: `ID is the note's UUID.`},
		},
	}
}

func (UpdateMemorySettingsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateMemorySettingsRequest turns memory on or off for the caller.`,
		Fields: map[string]apidoc.Field{
			"Enabled": {Doc: `Enabled is false to stop agents reading or writing anything about the caller, and true to let them again.`},
		},
	}
}

func (ListProjectMemoriesRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListProjectMemoriesRequest selects a page of the notes agents keep about a project.`,
		Fields: map[string]apidoc.Field{
			"ProjectID": {Doc: `ProjectID is the project's UUID.`},
			"Page":      {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
		},
	}
}

func (DeleteProjectMemoryRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `DeleteProjectMemoryRequest names one note of a project's memory.`,
		Fields: map[string]apidoc.Field{
			"ProjectID": {Doc: `ProjectID is the project's UUID.`},
			"ID":        {Doc: `ID is the note's UUID.`},
		},
	}
}

func (UpdateMemoryReviewRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateMemoryReviewRequest approves or rejects knowledge an agent proposes to share with every user of that agent.`,
		Fields: map[string]apidoc.Field{
			"ID":      {Doc: `ID is the note's UUID.`},
			"AgentID": {Doc: `AgentID is the name of the agent the knowledge belongs to.`},
			"Version": {Doc: `Version is the version of the note the reviewer read. If the note changed since, the request fails with 409.`},
			"State":   {Doc: `State is approved or rejected. Any other value fails with 422.`},
		},
	}
}
