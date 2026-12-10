// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

type BuilderSkill struct {
	Name        string `json:"name" example:"Summarize"`
	Description string `json:"description" example:"Summarize a body of text."`
}

type BuilderAgent struct {
	Name        string         `json:"name" example:"Support"`
	DisplayName string         `json:"displayName" example:"Support"`
	Description string         `json:"description" example:"Answers questions about open tickets."`
	Skills      []BuilderSkill `json:"skills"`
}

type BuilderTurn struct {
	Role    string `json:"role" example:"user"`
	Content string `json:"content" example:"Send me a digest every weekday morning."`
}

type CreateScheduledTaskBuilderMessageRequest struct {
	Message             string         `json:"message" example:"Send me a digest every weekday morning."`
	ConversationHistory []BuilderTurn  `json:"conversationHistory"`
	CurrentTask         map[string]any `json:"currentTask" example:"{\"name\":\"Daily digest\"}"`
	AvailableAgents     []BuilderAgent `json:"availableAgents"`
	ClientSurface       string         `header:"X-Sam-Client-Surface" json:"-" example:"ui"`
}

type BuilderSuggestion struct {
	Name   string `json:"name" example:"Support"`
	Reason string `json:"reason" example:"It reads the ticket queue."`
}

type BuilderInlineComponent struct {
	Type        string              `json:"type" example:"agent_picker"`
	Prompt      string              `json:"prompt" example:"Which agent should write the digest?"`
	Suggestions []BuilderSuggestion `json:"suggestions"`
	AllowOther  bool                `json:"allowOther" example:"true"`
}

type BuilderReply struct {
	Message         string                  `json:"message" example:"I set a weekday 9 AM schedule. Which agent should write the digest?"`
	TaskUpdates     map[string]any          `json:"taskUpdates" example:"{\"scheduleType\":\"cron\",\"scheduleExpression\":\"0 9 * * 1-5\"}"`
	Confidence      float64                 `json:"confidence" example:"0.8"`
	ReadyToSave     bool                    `json:"readyToSave" example:"false"`
	InlineComponent *BuilderInlineComponent `json:"inlineComponent"`
	IsError         bool                    `json:"isError" example:"false"`
	IsWarning       bool                    `json:"isWarning" example:"false"`
}

type CheckScheduleConflictRequest struct {
	Instructions       string  `json:"instructions" example:"Generate a daily report."`
	ScheduleType       string  `json:"scheduleType" example:"interval"`
	ScheduleExpression string  `json:"scheduleExpression" example:"5m"`
	Timezone           string  `json:"timezone" example:"UTC"`
	TargetAgent        *string `json:"targetAgent" example:"Support"`
	ClientSurface      string  `header:"X-Sam-Client-Surface" json:"-" example:"ui"`
}

type ScheduleConflict struct {
	Conflict       bool     `json:"conflict" example:"true"`
	Reason         *string  `json:"reason" example:"The instructions ask for a daily report but the schedule fires every 5 minutes."`
	AffectedFields []string `json:"affectedFields" example:"[\"scheduleExpression\"]"`
}

func ScheduledTaskBuilderRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodPost, Path: "/scheduledTasks/builder/chat", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatScheduledTaskBuilderMessage", Summary: "Create a scheduled task builder message",
				Text: "Sends the user's next message to the assistant that helps write a scheduled task, and returns its reply with the task fields it filled in. " +
					"Send the conversation and the task back on every call: the assistant keeps no state. A model failure is not an HTTP error. It answers with isError true and a message to show. " +
					"A machine credential answers 403.",
				Errors: []int{http.StatusForbidden}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.CreateBuilderMessage), "Unable to reach the task builder")},
		{Method: http.MethodGet, Path: "/scheduledTasks/builder/greeting", Gate: GateSignedIn, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatScheduledTaskBuilderGreeting", Summary: "Get the greeting of the scheduled task builder",
				Text: "Returns the message the assistant opens the conversation with, in the shape of a reply. It asks no model.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.ReadBuilderGreeting), "Unable to get the task builder greeting")},
		{Method: http.MethodPost, Path: "/scheduledTasks/builder/conflictChecks", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "checkChatScheduledTaskConflict", Summary: "Create a check of a schedule against its instructions",
				Text: "Asks a model whether the task's instructions disagree with its schedule, such as a daily report scheduled every 5 minutes. It flags a conflict only when the model is highly confident, and answers conflict false when the model is unsure or fails, so it never blocks saving. It stores nothing.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.CheckScheduleConflict), "Unable to check the schedule")},
	}
}
