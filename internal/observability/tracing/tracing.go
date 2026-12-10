// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"sync/atomic"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const ScopeName = "github.com/SolaceProducts/solace-agent-mesh"

const (
	AttrLSSpanKind               = "langsmith.span.kind"
	AttrLSMetaPrefix             = "langsmith.metadata."
	AttrInputValue               = "input.value"
	AttrOutputValue              = "output.value"
	AttrSAMTraceID               = "sam.trace_id"
	AttrSAMTaskID                = "sam.task_id"
	AttrSAMAgent                 = "sam.agent_name"
	AttrSAMPaused                = "sam.turn.paused"
	AttrSAMTurnResumed           = "sam.turn.resumed"
	AttrSAMTurnCancelled         = "sam.turn.cancelled"
	AttrSAMTurnHandedOff         = "sam.turn.handed_off"
	AttrSAMTurnDroppedRedelivery = "sam.turn.dropped_redelivery"
	AttrSAMToolPendingAuth       = "sam.tool.pending_auth"
	AttrSAMRequestForgotten      = "sam.request.forgotten"
	AttrSAMLLMCancelled          = "sam.llm.cancelled"
	AttrErrorType                = "error.type"
	AttrSAMToolKind              = "sam.tool.kind"
	AttrSAMToolCategory          = "sam.tool.category"
	AttrSAMWorkflowID            = "sam.workflow.id"
	AttrSAMWorkflowNodeID        = "sam.workflow.node_id"
	AttrUserID                   = "user.id"
)

const (
	AttrHTTPRequestMethod         = "http.request.method"
	AttrHTTPRequestMethodOriginal = "http.request.method_original"
	AttrHTTPRequestResendCount    = "http.request.resend_count"
	AttrHTTPResponseStatusCode    = "http.response.status_code"
	AttrNetworkProtocolVersion    = "network.protocol.version"
	AttrServerAddress             = "server.address"
	AttrServerPort                = "server.port"
	AttrURLFull                   = "url.full"
	AttrURLTemplate               = "url.template"
)

const (
	AttrGenAIOperationName  = "gen_ai.operation.name"
	AttrGenAIProviderName   = "gen_ai.provider.name"
	AttrGenAIRequestModel   = "gen_ai.request.model"
	AttrGenAIConversationID = "gen_ai.conversation.id"
	AttrGenAIAgentID        = "gen_ai.agent.id"
	AttrGenAIAgentName      = "gen_ai.agent.name"
	AttrGenAIAgentVersion   = "gen_ai.agent.version"
	AttrGenAIWorkflowName   = "gen_ai.workflow.name"
	AttrGenAIToolName       = "gen_ai.tool.name"
	AttrGenAIToolType       = "gen_ai.tool.type"
	AttrGenAIToolCallID     = "gen_ai.tool.call.id"
)

const (
	AttrMessagingSystem              = "messaging.system"
	AttrMessagingOperationType       = "messaging.operation.type"
	AttrMessagingOperationName       = "messaging.operation.name"
	AttrMessagingDestinationName     = "messaging.destination.name"
	AttrMessagingDestinationTemplate = "messaging.destination.template"
	AttrMessagingMessageBodySize     = "messaging.message.body.size"
	AttrSAMMessagingGuaranteed       = "sam.messaging.guaranteed"
)

const (
	MessagingSystemSolace         = "solace"
	MessagingSystemDevBroker      = "sam_devbroker"
	MessagingOperationTypeSend    = "send"
	MessagingOperationTypeProcess = "process"
	MessagingOperationPublish     = "publish"
	MessagingOperationProcess     = "process"
)

const (
	OperationChat        = "chat"
	OperationExecuteTool = "execute_tool"
	OperationInvokeAgent = "invoke_agent"
)

const (
	KindLLM   = "llm"
	KindChain = "chain"
	KindTool  = "tool"
)

func LangSmithSpanKind(operation string) string {
	switch operation {
	case OperationChat:
		return KindLLM
	case OperationExecuteTool:
		return KindTool
	}
	return KindChain
}

type pipeline struct {
	provider   trace.TracerProvider
	propagator propagation.TextMapPropagator
}

var current atomic.Pointer[pipeline]

func init() {
	current.Store(&pipeline{
		provider:   noop.NewTracerProvider(),
		propagator: propagation.NewCompositeTextMapPropagator(),
	})
}

func Install(tp trace.TracerProvider) (restore func()) {
	prev := current.Swap(&pipeline{
		provider:   tp,
		propagator: propagation.TraceContext{},
	})
	return func() { current.Store(prev) }
}

func Tracer() trace.Tracer {
	return current.Load().provider.Tracer(ScopeName)
}

func propagator() propagation.TextMapPropagator {
	return current.Load().propagator
}
