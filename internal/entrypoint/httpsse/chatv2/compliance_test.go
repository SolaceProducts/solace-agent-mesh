// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"reflect"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract/compliancetest"
)

var answersNotResources = map[reflect.Type]bool{
	configType():                            true,
	loginConfigType():                       true,
	reflect.TypeFor[ChatUserCapabilities](): true,
	reflect.TypeFor[SendResponse]():         true,
	reflect.TypeFor[MemorySettings]():       true,
	reflect.TypeFor[MemoryErasure]():        true,
	reflect.TypeFor[SchedulePreview]():      true,
	reflect.TypeFor[BuilderReply]():         true,
	reflect.TypeFor[ScheduleConflict]():     true,
	reflect.TypeFor[VolumeFile]():           true,
	reflect.TypeFor[VolumeUsage]():          true,
	reflect.TypeFor[PromptImportResult]():   true,
}

func TestChatRoutesMeetTheV2Contract(t *testing.T) {
	compliancetest.Check(t, compliancetest.Config{
		Gates:   GateDocs,
		Results: answersNotResources,
		OpenObjects: map[string]string{
			"SendMessage.parts":    "A2A content parts are a polymorphic union (text, data, file) that the gateway passes to the agent as sent",
			"SendMessage.metadata": "A2A message metadata is open by the protocol; the gateway reads agent_name and project_id and passes the rest on",
			"PendingInput.request": "The user_input_request is the A2A data part the agent defines, with a surface in the A2UI catalog; the gateway passes it on as the agent sent it",
			"UserInputAnswer.data": "The answer is the data model of the question's A2UI surface, which the agent defines and the gateway passes on unread",
			"TaskMessage.parts":    "A2A content parts are a polymorphic union (text, data, file) that the agent defines and the gateway passes on unread",
			"Bubble.parts":         "A bubble's parts are A2A content parts, a polymorphic union (text, data, file) that the client writes and the gateway reads only for the files they name",
			"UnconsumedEvent.data": "The data is the A2A event the agent defined, which the gateway buffered and passes on unread",
			"ChatArtifact.schema":  "The schema is the structure the store inferred from a CSV, JSON or YAML file, a JSON Schema whose keys depend on the file",
			"TaskArtifact.parts":   "A2A content parts are a polymorphic union (text, data, file) that the agent defines and the gateway passes on unread",

			"ScheduledTask.taskMessage":                            "The message is the A2A content parts the user wrote, or a text, which the gateway stores and sends to the agent as written",
			"ScheduledTask.taskMetadata":                           "The metadata is the user's own keys, such as project_id, which the gateway stores and sends with the message as written",
			"ScheduledTask.notificationConfig":                     "The notification config is a document whose keys depend on the channels it names, which the gateway validates when it is written and stores as written",
			"CreateScheduledTaskRequest.taskMessage":               "The message is the A2A content parts the user wrote, or a text, which the gateway stores and sends to the agent as written",
			"CreateScheduledTaskRequest.taskMetadata":              "The metadata is the user's own keys, such as project_id, which the gateway stores and sends with the message as written",
			"CreateScheduledTaskRequest.notificationConfig":        "The notification config is a document whose keys depend on the channels it names, which the gateway validates when it is written and stores as written",
			"UpdateScheduledTaskRequest.taskMessage":               "The message is the A2A content parts the user wrote, or a text, which the gateway stores and sends to the agent as written",
			"UpdateScheduledTaskRequest.taskMetadata":              "The metadata is the user's own keys, such as project_id, which the gateway stores and sends with the message as written",
			"UpdateScheduledTaskRequest.notificationConfig":        "The notification config is a document whose keys depend on the channels it names, which the gateway validates when it is written and stores as written",
			"ScheduledTaskExecution.resultSummary":                 "The summary is what the run recorded, whose keys the executor defines and older runs spell differently, so the gateway passes it on as stored",
			"ScheduledTaskExecution.artifacts":                     "The artifacts are the file records the run stored, whose keys the executor defines, so the gateway passes them on as stored",
			"ScheduledTaskExecution.notificationsSent":             "The notifications are the delivery records the notifier stored, whose keys depend on the channel, so the gateway passes them on as stored",
			"ScheduledTaskExecution.taskSnapshot":                  "The snapshot is the task as the executor copied it when the run started, which holds the message and metadata the user wrote, so the gateway passes it on as stored",
			"CreateScheduledTaskBuilderMessageRequest.currentTask": "The task is the form's fields keyed as a scheduled task's, which the builder reads leniently and the client edits freely",
			"BuilderReply.taskUpdates":                             "The updates are the task fields the model chose to fill in, keyed as a scheduled task's, which differ from one reply to the next",
		},
		WirePackage: configType().PkgPath(),
	}, Routes(Deps{}))
}
