// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (BuilderSkill) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderSkill is one thing an agent says it can do, as the builder is told.`,
		Fields: map[string]apidoc.Field{
			"Name":        {Doc: `Name is the skill's title.`},
			"Description": {Doc: `Description says what the skill does.`},
		},
	}
}

func (BuilderAgent) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderAgent describes an agent the builder may choose for the task.`,
		Fields: map[string]apidoc.Field{
			"Name":        {Doc: `Name is the agent's name, which a task's targetAgentName takes.`},
			"DisplayName": {Doc: `DisplayName is the name to show people.`},
			"Description": {Doc: `Description says what the agent does.`},
			"Skills":      {Doc: `Skills are what the agent says it can do. The builder uses them to decide whether the agent can do what the user asks.`},
		},
	}
}

func (BuilderTurn) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderTurn is one message of the conversation with the builder.`,
		Fields: map[string]apidoc.Field{
			"Role":    {Doc: `Role is user or assistant.`},
			"Content": {Doc: `Content is the message's text.`},
		},
	}
}

func (CreateScheduledTaskBuilderMessageRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateScheduledTaskBuilderMessageRequest sends the user's next message to the scheduled task builder.`,
		Fields: map[string]apidoc.Field{
			"Message":             {Doc: `Message is what the user says. A blank message fails with 422.`},
			"ConversationHistory": {Doc: `ConversationHistory is the conversation so far, oldest first. The builder reads the most recent turns.`},
			"CurrentTask":         {Doc: `CurrentTask is the task as the form holds it now: the fields the builder has filled in or the user has edited, keyed as a scheduled task's.`},
			"AvailableAgents":     {Doc: `AvailableAgents are the agents the builder may choose from.`},
			"ClientSurface":       {Doc: `ClientSurface tells the gateway which client is calling, for usage reporting: ui, cli or api. Any other value counts as api.`},
		},
	}
}

func (BuilderSuggestion) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderSuggestion is one agent the builder offers the user.`,
		Fields: map[string]apidoc.Field{
			"Name":   {Doc: `Name is the agent's name.`},
			"Reason": {Doc: `Reason says why the agent fits. Empty when the builder gave none.`},
		},
	}
}

func (BuilderInlineComponent) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderInlineComponent asks the client to show a control inside the reply.`,
		Fields: map[string]apidoc.Field{
			"Type":        {Doc: `Type is agent_picker, a list of agents for the user to choose from.`},
			"Prompt":      {Doc: `Prompt is the question to show above the choices.`},
			"Suggestions": {Doc: `Suggestions are the agents to offer, best first.`},
			"AllowOther":  {Doc: `AllowOther is true when the user may name an agent that is not offered.`},
		},
	}
}

func (BuilderReply) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `BuilderReply is what the scheduled task builder answers.`,
		Fields: map[string]apidoc.Field{
			"Message":         {Doc: `Message is the reply to show the user. When isError is true it says what went wrong instead.`},
			"TaskUpdates":     {Doc: `TaskUpdates are the task fields the builder filled in or changed, keyed as a scheduled task's.`},
			"Confidence":      {Doc: `Confidence is how sure the builder is of the task, from 0 to 1.`},
			"ReadyToSave":     {Doc: `ReadyToSave is true when the task has everything it needs.`},
			"InlineComponent": {Doc: `InlineComponent is a control to show with the reply. Null when there is none.`},
			"IsError":         {Doc: `IsError is true when message reports a failure instead of a reply.`},
			"IsWarning":       {Doc: `IsWarning is true when an error reply reports that a usage budget is spent or cannot be confirmed yet, rather than a fault, so a client shows it as a warning.`},
		},
	}
}

func (CheckScheduleConflictRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CheckScheduleConflictRequest asks whether a task's instructions disagree with its schedule.`,
		Fields: map[string]apidoc.Field{
			"Instructions":       {Doc: `Instructions are what the task tells the agent to do.`},
			"ScheduleType":       {Doc: `ScheduleType is cron, interval or one_time.`},
			"ScheduleExpression": {Doc: `ScheduleExpression is the schedule, read according to scheduleType.`},
			"Timezone":           {Doc: `Timezone is the IANA time zone the schedule is read in.`},
			"TargetAgent":        {Doc: `TargetAgent is the name of the agent the task is for.`},
			"ClientSurface":      {Doc: `ClientSurface tells the gateway which client is calling, for usage reporting: ui, cli or api. Any other value counts as api.`},
		},
	}
}

func (ScheduleConflict) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ScheduleConflict says whether a task's instructions disagree with its schedule.`,
		Fields: map[string]apidoc.Field{
			"Conflict":       {Doc: `Conflict is true when the model is highly confident that the instructions and the schedule disagree. An uncertain answer and a failed check are false, so a check never blocks saving.`},
			"Reason":         {Doc: `Reason says what disagrees. Null when conflict is false.`},
			"AffectedFields": {Doc: `AffectedFields are the task fields to change to resolve the conflict.`},
		},
	}
}
