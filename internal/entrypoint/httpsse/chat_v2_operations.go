// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/eventlog"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
)

const inProgressOperationFailsWithoutTerminalEventAfter = 30 * time.Minute

const operationStalledMessage = "The project's files were saved, but rebuilding the search index for them did not finish. Change a file to try again."

const operationUnconvertedMessage = "The project's files were saved and indexed, but some files could not be converted to text and are not searchable."

const operationFailedMessage = "The project's files were saved, but rebuilding the search index for them failed. Change a file to try again."

var errIndexingUnavailable = &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: "Indexing is not available on this gateway."}

type operationEvent struct {
	Type          string `json:"type"`
	CreatedBy     string `json:"createdBy"`
	ResourceID    string `json:"resourceId"`
	OperationType string `json:"operationType"`
}

func operationLocation(operationID string) string {
	return chatv2.Prefix + "/operations/" + operationID
}

func (ix *projectIndexer) acceptedIndexing(projectID, userID, token string, rebuild bool) (apicontract.Accepted, error) {
	operationID := ix.acceptOperation(projectID, userID, token, rebuild)
	if operationID == "" {
		return apicontract.Accepted{}, errIndexingUnavailable
	}
	return indexingAccepted(operationID, projectID, userID, rebuild), nil
}

func indexingAccepted(operationID, projectID, userID string, rebuild bool) apicontract.Accepted {
	now := apicontract.Instant(time.Now().UnixMilli())
	op := apicontract.Operation{
		ID: operationID, Type: apicontract.OperationResource, ResourceID: &projectID,
		OperationType: chatv2.OperationIndexProject, CreatedBy: userID, CreatedTime: now, Status: apicontract.OperationPending,
	}
	if !rebuild {
		op.Status, op.CompletedTime = apicontract.OperationSucceeded, now
	}
	return apicontract.Accepted{Operation: op, Location: operationLocation(operationID)}
}

type operationReader struct {
	eventLog eventlog.TaskEventLog
	now      func() time.Time
}

func (r operationReader) read(ctx context.Context, callerID string, req apicontract.IDRequest) (apicontract.Operation, error) {
	events, err := r.eventLog.Replay(ctx, req.ID, 0)
	if err != nil {
		return apicontract.Operation{}, err
	}
	accepted, ok := acceptedOperation(events, callerID)
	if !ok {
		return apicontract.Operation{}, chatv2.OperationNotFound()
	}
	op := apicontract.Operation{
		ID: req.ID, Type: apicontract.OperationResource, ResourceID: apicontract.NullIfEmpty(&accepted.ResourceID),
		OperationType: accepted.OperationType, CreatedBy: accepted.CreatedBy,
		CreatedTime: apicontract.Instant(events[0].Timestamp), Status: apicontract.OperationInProgress,
	}
	op = settleOperation(op, events[1:])
	if op.Status == apicontract.OperationInProgress && r.stale(op.CreatedTime) {
		op.Status = apicontract.OperationFailed
		op.Error = &apicontract.OperationError{Message: operationStalledMessage, ErrorID: op.ID}
	}
	return op, nil
}

func (r operationReader) stale(created apicontract.Instant) bool {
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	return now().Sub(time.UnixMilli(int64(created))) > inProgressOperationFailsWithoutTerminalEventAfter
}

func acceptedOperation(events []eventlog.Event, callerID string) (operationEvent, bool) {
	if len(events) == 0 || events[0].EventType != indexEventType {
		return operationEvent{}, false
	}
	var accepted operationEvent
	if json.Unmarshal(events[0].Payload, &accepted) != nil || accepted.Type != indexTaskAccepted {
		return operationEvent{}, false
	}
	return accepted, artifact.SameOwner(accepted.CreatedBy, callerID)
}

func settleOperation(op apicontract.Operation, events []eventlog.Event) apicontract.Operation {
	unconverted := false
	for _, e := range events {
		var body operationEvent
		if json.Unmarshal(e.Payload, &body) != nil {
			continue
		}
		switch body.Type {
		case "conversion_failed":
			unconverted = true
		case "indexing_failed", "task_error":
			op.Status = apicontract.OperationFailed
			op.CompletedTime = apicontract.Instant(e.Timestamp)
		case "task_completed":
			if op.Status != apicontract.OperationFailed {
				op.Status = apicontract.OperationSucceeded
				op.CompletedTime = apicontract.Instant(e.Timestamp)
			}
		}
	}
	if op.Status == apicontract.OperationFailed {
		op.Error = &apicontract.OperationError{Message: operationFailedMessage, ErrorID: op.ID}
	} else if unconverted && op.Status == apicontract.OperationSucceeded {
		op.Error = &apicontract.OperationError{Message: operationUnconvertedMessage, ErrorID: op.ID}
	}
	return op
}

type operationHandler struct {
	core   *entrypoint.GatewayCore
	reader operationReader
}

func (h *operationHandler) callerID(ctx context.Context) string {
	return resolveUserIDCtx(ctx, h.core)
}

func (h *operationHandler) readChatOperation(ctx context.Context, req apicontract.IDRequest) (apicontract.Operation, error) {
	return h.reader.read(ctx, h.callerID(ctx), req)
}

func (h *operationHandler) chatV2Routes() []apicontract.Route {
	return chatv2.OperationRoutes(chatv2.Deps{ReadOperation: h.readChatOperation})
}
