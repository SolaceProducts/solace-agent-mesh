// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (Feedback) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `Feedback is the rating a user gave to the answer of one task.`,
		Fields: map[string]apidoc.Field{
			"ID":               {Doc: `ID identifies the feedback.`},
			"Type":             {Doc: `Type is always "feedback".`},
			"TaskID":           {Doc: `TaskID is the task whose answer was rated.`},
			"SessionID":        {Doc: `SessionID is the session the task ran in.`},
			"UserID":           {Doc: `UserID is the user who gave the feedback.`},
			"Rating":           {Doc: `Rating is up or down.`},
			"Comment":          {Doc: `Comment is the text the user added. It is null when the user added none.`},
			"ShareTaskContent": {Doc: `ShareTaskContent is true when the user agreed to share the task's content with the people who review feedback.`},
			"CreatedTime":      {Doc: `CreatedTime is when the feedback was first given.`},
			"UpdatedTime":      {Doc: `UpdatedTime is when the feedback last changed.`},
		},
	}
}

func (CreateFeedbackRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateFeedbackRequest rates the answer of one task.`,
		Fields: map[string]apidoc.Field{
			"TaskID":    {Doc: `TaskID is the task whose answer is rated. It must be a UUID of a task the caller started.`},
			"SessionID": {Doc: `SessionID is the session the task ran in. It must be a UUID of a session the caller owns.`},
			"Rating":    {Doc: `Rating is up or down.`},
			"Comment":   {Doc: `Comment is optional text to explain the rating.`},
		},
	}
}

func (ListFeedbackRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListFeedbackRequest selects a page of the feedback the caller gave.`,
		Fields: map[string]apidoc.Field{
			"Page":      {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"TaskID":    {Doc: `TaskID keeps only the feedback for this task. It must be a UUID.`},
			"SessionID": {Doc: `SessionID keeps only the feedback for this session. It must be a UUID.`},
			"Rating":    {Doc: `Rating keeps only up or only down feedback.`},
			"FromTime":  {Doc: `FromTime keeps only feedback updated at or after this RFC 3339 time.`},
			"ToTime":    {Doc: `ToTime keeps only feedback updated at or before this RFC 3339 time.`},
		},
	}
}
