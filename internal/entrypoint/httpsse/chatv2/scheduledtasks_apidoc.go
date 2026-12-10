// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import "github.com/SolaceProducts/solace-agent-mesh/internal/apidoc"

func (ScheduledTask) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ScheduledTask is a message that Agent Mesh sends to an agent or workflow on a schedule.`,
		Fields: map[string]apidoc.Field{
			"ID":                      {Doc: `ID is the task's UUID.`},
			"Type":                    {Doc: `Type is always "scheduledTask".`},
			"Name":                    {Doc: `Name is the task's name, unique among the tasks of its owner.`},
			"Description":             {Doc: `Description says what the task is for. Null when it has none.`},
			"ScheduleType":            {Doc: `ScheduleType is cron, interval or one_time.`},
			"ScheduleExpression":      {Doc: `ScheduleExpression is the schedule, read according to scheduleType: a five-field cron expression, an interval such as 30m, or an RFC 3339 time for one_time.`},
			"Timezone":                {Doc: `Timezone is the IANA time zone the schedule is read in.`},
			"TargetAgentName":         {Doc: `TargetAgentName is the name of the agent or workflow the message is sent to.`},
			"TargetType":              {Doc: `TargetType is agent or workflow.`},
			"TaskMessage":             {Doc: `TaskMessage is what is sent: a list of A2A content parts, each an object whose kind is text, data or file, or a text.`},
			"TaskMetadata":            {Doc: `TaskMetadata is metadata sent with the message, such as project_id. Null when there is none.`},
			"Enabled":                 {Doc: `Enabled is true while the schedule fires. A disabled task can still be run on demand.`},
			"Status":                  {Doc: `Status is active for an enabled task, error for an enabled task whose last runs failed, and paused for a disabled one.`},
			"MaxRetries":              {Doc: `MaxRetries is how many times a failed run is tried again.`},
			"RetryDelaySeconds":       {Doc: `RetryDelaySeconds is the wait between tries.`},
			"TimeoutSeconds":          {Doc: `TimeoutSeconds is how long a run may take before it counts as timed out.`},
			"Source":                  {Doc: `Source says where the task came from: ui, chat or config. A config task is read-only except for enabled.`},
			"RunCount":                {Doc: `RunCount is how many runs the task has started.`},
			"ConsecutiveFailureCount": {Doc: `ConsecutiveFailureCount is how many runs in a row have failed.`},
			"NotificationConfig":      {Doc: `NotificationConfig says who is told when a run ends. Null when the task has none of its own, which notifies its owner on success and on failure with the files the run produced.`},
			"NextRunTime":             {Doc: `NextRunTime is when the schedule fires next. Null for a disabled task and for a one-time task that has fired.`},
			"LastRunTime":             {Doc: `LastRunTime is when the schedule last fired. Null when it has not.`},
			"CreatedBy":               {Doc: `CreatedBy identifies the user who created the task.`},
			"OwnerID":                 {Doc: `OwnerID is the id of the user who owns the task. Null for a namespace-level task declared by configuration, which every caller in the namespace can see.`},
			"RunAs":                   {Doc: `RunAs is the service account the task's runs execute as, written system:<name>. Null when the runs execute as the task's owner.`},
			"CreatedTime":             {Doc: `CreatedTime is when the task was created.`},
			"UpdatedTime":             {Doc: `UpdatedTime is when the task last changed.`},
			"LastExecution":           {Doc: `LastExecution is the most recent run, in any state. Null when the task has not run. Only a read of one task or a list carries it.`},
			"LastCompletedExecution":  {Doc: `LastCompletedExecution is the most recent run that ended. Null when none has.`},
		},
	}
}

func (ScheduledTaskRunSummary) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ScheduledTaskRunSummary is the short form of a run that goes with a task.`,
		Fields: map[string]apidoc.Field{
			"ID":               {Doc: `ID is the run's UUID. Read it from the scheduled task executions.`},
			"Status":           {Doc: `Status is pending, running, completed, quiet, failed, timeout, cancelled or skipped.`},
			"ScheduledForTime": {Doc: `ScheduledForTime is when the run was due.`},
			"StartedTime":      {Doc: `StartedTime is when the run started. Null until it has.`},
			"CompletedTime":    {Doc: `CompletedTime is when the run ended. Null until it has.`},
			"DurationMs":       {Doc: `DurationMs is how long the run took. Null until it has ended.`},
			"ErrorMessage":     {Doc: `ErrorMessage says why the run failed. Null for a run that did not fail.`},
			"TriggerType":      {Doc: `TriggerType is scheduled for a run the schedule started and manual for one a user started.`},
		},
	}
}

func (ScheduledTaskExecution) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ScheduledTaskExecution is one run of a scheduled task.`,
		Fields: map[string]apidoc.Field{
			"ID":                {Doc: `ID is the run's UUID.`},
			"Type":              {Doc: `Type is always "scheduledTaskExecution".`},
			"ScheduledTaskID":   {Doc: `ScheduledTaskID is the UUID of the task that was run.`},
			"Status":            {Doc: `Status is pending, running, completed, quiet, failed, timeout, cancelled or skipped.`},
			"A2ATaskID":         {Doc: `A2ATaskID is the UUID of the chat task the run sent to the agent, which the tasks routes read. Null until the run is sent.`},
			"SessionID":         {Doc: `SessionID is the UUID of the chat session the run created. Only the user who owns that session reads it, through the sessions routes. Null until the session exists.`},
			"ScheduledForTime":  {Doc: `ScheduledForTime is when the run was due.`},
			"StartedTime":       {Doc: `StartedTime is when the run started. Null until it has.`},
			"CompletedTime":     {Doc: `CompletedTime is when the run ended. Null until it has.`},
			"DurationMs":        {Doc: `DurationMs is how long the run took. Null until it has ended.`},
			"ResultSummary":     {Doc: `ResultSummary is what the run produced: the agent's answer in agentResponse, and the messages exchanged. Null until the run ends.`},
			"ErrorMessage":      {Doc: `ErrorMessage says why the run failed. Null for a run that did not fail.`},
			"Artifacts":         {Doc: `Artifacts lists the files the run produced. Null until the run ends.`},
			"NotificationsSent": {Doc: `NotificationsSent lists the notifications sent about the run. Null when none was.`},
			"RetryCount":        {Doc: `RetryCount is how many times the run was tried again.`},
			"TriggerType":       {Doc: `TriggerType is scheduled for a run the schedule started and manual for one a user started.`},
			"TriggeredBy":       {Doc: `TriggeredBy identifies the user who started a manual run. Null for a scheduled one.`},
			"TaskSnapshot":      {Doc: `TaskSnapshot is the task as it was when the run started, so a run can be read after its task changed or was deleted. Null for a run recorded before snapshots were kept.`},
			"RunAs":             {Doc: `RunAs is the service account the run executed as, written system:<name>. Null when it executed as the task's owner.`},
		},
	}
}

func (SchedulerStatus) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `SchedulerStatus is what the scheduler of this gateway is doing.`,
		Fields: map[string]apidoc.Field{
			"ID":                     {Doc: `ID is the id of the gateway instance that answered.`},
			"Type":                   {Doc: `Type is always "schedulerStatus".`},
			"Namespace":              {Doc: `Namespace is the namespace the counts cover.`},
			"ActiveTasksCount":       {Doc: `ActiveTasksCount is how many enabled tasks the namespace holds.`},
			"RunningExecutionsCount": {Doc: `RunningExecutionsCount is how many runs are in progress.`},
			"PendingExecutionsCount": {Doc: `PendingExecutionsCount is how many runs are recorded and waiting to be sent.`},
		},
	}
}

func (SchedulePreview) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `SchedulePreview is the next times a schedule would fire.`,
		Fields: map[string]apidoc.Field{
			"NextTimes":          {Doc: `NextTimes are the next firing times, soonest first.`},
			"ScheduleType":       {Doc: `ScheduleType is the schedule type that was previewed.`},
			"ScheduleExpression": {Doc: `ScheduleExpression is the expression that was previewed.`},
			"Timezone":           {Doc: `Timezone is the time zone the schedule was read in.`},
		},
	}
}

func (ListScheduledTasksRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListScheduledTasksRequest selects a page of the scheduled tasks the caller may see, newest first.`,
		Fields: map[string]apidoc.Field{
			"Page":      {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"Ownership": {Doc: `Ownership is mine for the caller's own tasks, or namespace for those and the namespace-level tasks that have no owner. Leave it out for namespace. Any other value fails with 422.`},
			"Enabled":   {Doc: `Enabled limits the list to enabled tasks when it is true. Any other value fails with 422. Leave it out to list every task.`},
		},
	}
}

func (CreateScheduledTaskRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `CreateScheduledTaskRequest creates a scheduled task owned by the caller.`,
		Fields: map[string]apidoc.Field{
			"Name":               {Doc: `Name names the task. It is trimmed, and must be unique among the caller's tasks.`},
			"Description":        {Doc: `Description says what the task is for.`},
			"ScheduleType":       {Doc: `ScheduleType is cron, interval or one_time.`},
			"ScheduleExpression": {Doc: `ScheduleExpression is the schedule, read according to scheduleType.`},
			"Timezone":           {Doc: `Timezone is the IANA time zone the schedule is read in. Leave it out for UTC.`},
			"TargetAgentName":    {Doc: `TargetAgentName is the name of the agent or workflow to send the message to. An agent must be registered with the gateway.`},
			"TargetType":         {Doc: `TargetType is agent or workflow. Leave it out for agent.`},
			"TaskMessage":        {Doc: `TaskMessage is what to send: a text that is not blank, or a list of A2A content parts with at least one text or data part that is not empty. Anything else fails with 422.`},
			"TaskMetadata":       {Doc: `TaskMetadata is metadata to send with the message, such as project_id. It must be an object; anything else fails with 422.`},
			"MaxRetries":         {Doc: `MaxRetries is how many times a failed run is tried again, from 0 to 10. Leave it out for 0.`},
			"RetryDelaySeconds":  {Doc: `RetryDelaySeconds is the wait between tries, from 0 to 86400. Leave it out for 60.`},
			"TimeoutSeconds":     {Doc: `TimeoutSeconds is how long a run may take, from 1 to 604800. Leave it out for 3600.`},
			"NotificationConfig": {Doc: `NotificationConfig says who is told when a run ends. Leave it out, or send null, to notify the owner on success and failure with the files the run produced.`},
			"Source":             {Doc: `Source says where the task came from: ui or chat. Leave it out for ui. Any other value fails with 422.`},
			"Enabled":            {Doc: `Enabled is false to create the task without firing its schedule. Leave it out for true.`},
			"RunAs":              {Doc: `RunAs is the service account the task's runs execute as, written system:<name>. Leave it out, or send null, to run as the caller. Only a super administrator may set it, and only where the deployment turns the feature on: anyone else gets 403, and a service account that does not exist or holds no role fails with 422.`},
		},
	}
}

func (UpdateScheduledTaskRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `UpdateScheduledTaskRequest changes only the fields it includes. A request that includes none fails with 422.`,
		Fields: map[string]apidoc.Field{
			"ID":                 {Doc: `ID is the task's UUID.`},
			"Name":               {Doc: `Name is the task's new name. Leave it out to keep it. Null or an empty string fails with 422.`},
			"Description":        {Doc: `Description is the task's new description. Leave it out to keep it. Null clears it.`},
			"ScheduleType":       {Doc: `ScheduleType is cron, interval or one_time. Leave it out to keep it. Null fails with 422.`},
			"ScheduleExpression": {Doc: `ScheduleExpression is the new schedule. Leave it out to keep it. Null fails with 422.`},
			"Timezone":           {Doc: `Timezone is the new IANA time zone. Leave it out to keep it. Null fails with 422.`},
			"TargetAgentName":    {Doc: `TargetAgentName is the agent or workflow to send the message to. Leave it out to keep it. Null fails with 422.`},
			"TargetType":         {Doc: `TargetType is agent or workflow. Leave it out to keep it. Null fails with 422.`},
			"TaskMessage":        {Doc: `TaskMessage is what to send, with the same rules as on create. Leave it out to keep it. Null fails with 422.`},
			"TaskMetadata":       {Doc: `TaskMetadata is metadata to send with the message. Leave it out to keep it. Null clears it.`},
			"MaxRetries":         {Doc: `MaxRetries is how many times a failed run is tried again, from 0 to 10. Leave it out to keep it. Null fails with 422.`},
			"RetryDelaySeconds":  {Doc: `RetryDelaySeconds is the wait between tries, from 0 to 86400. Leave it out to keep it. Null fails with 422.`},
			"TimeoutSeconds":     {Doc: `TimeoutSeconds is how long a run may take, from 1 to 604800. Leave it out to keep it. Null fails with 422.`},
			"Enabled":            {Doc: `Enabled turns the schedule on or off. Leave it out to keep it. Null fails with 422. A config task accepts only this field.`},
			"NotificationConfig": {Doc: `NotificationConfig says who is told when a run ends. Leave it out to keep it. Null clears it, which notifies the owner on success and failure.`},
			"RunAs":              {Doc: `RunAs is the service account the task's runs execute as, written system:<name>. Leave it out to keep it. Null clears it, so the runs execute as the owner; the owner may clear it, in the same request as other changes. Only a super administrator may set it, or change any field but enabled of a task that still has one; anyone else gets 403.`},
		},
	}
}

func (ListScheduledTaskExecutionsRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `ListScheduledTaskExecutionsRequest selects a page of runs of the scheduled tasks the caller may see.`,
		Fields: map[string]apidoc.Field{
			"Page":            {Doc: `Page is the pageNumber (1-based, default 1) and pageSize (1–100, default 20) query parameters.`},
			"Sort":            {Doc: `Sort orders by scheduledForTime, newest first unless it says scheduledForTime:asc.`},
			"ScheduledTaskID": {Doc: `ScheduledTaskID limits the list to the runs of one task, by UUID. A task the caller may not see has no runs for the caller.`},
			"A2ATaskID":       {Doc: `A2ATaskID limits the list to the run that sent the chat task with this UUID, which holds at most one.`},
			"Ownership":       {Doc: `Ownership is mine for the runs of the caller's own tasks, or namespace for those and the runs of namespace-level tasks that have no owner. Leave it out for namespace. Any other value fails with 422.`},
			"FromTime":        {Doc: `FromTime keeps only runs due at or after this RFC 3339 time.`},
			"ToTime":          {Doc: `ToTime keeps only runs due at or before this RFC 3339 time.`},
		},
	}
}

func (PreviewScheduleRequest) APIDoc() apidoc.Doc {
	return apidoc.Doc{
		Type: `PreviewScheduleRequest asks when a schedule would fire.`,
		Fields: map[string]apidoc.Field{
			"ScheduleType":       {Doc: `ScheduleType is cron, interval or one_time.`},
			"ScheduleExpression": {Doc: `ScheduleExpression is the schedule, read according to scheduleType.`},
			"Timezone":           {Doc: `Timezone is the IANA time zone the schedule is read in. Leave it out for UTC.`},
			"Count":              {Doc: `Count is how many times to list, up to 50. Leave it out for 5.`},
		},
	}
}
