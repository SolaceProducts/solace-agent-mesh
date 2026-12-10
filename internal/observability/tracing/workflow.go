// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

const OperationInvokeWorkflow = "invoke_workflow"

const (
	AttrSAMWorkflowExecutionID     = "sam.workflow.execution_id"
	AttrSAMWorkflowResumed         = "sam.workflow.resumed"
	AttrSAMWorkflowResumeReason    = "sam.workflow.resume_reason"
	AttrSAMWorkflowPaused          = "sam.workflow.paused"
	AttrSAMWorkflowHandedOff       = "sam.workflow.handed_off"
	AttrSAMWorkflowCancelled       = "sam.workflow.cancelled"
	AttrSAMWorkflowNodesSkipped    = "sam.workflow.nodes_skipped"
	AttrSAMWorkflowNodeType        = "sam.workflow.node.type"
	AttrSAMWorkflowNodeTarget      = "sam.workflow.node.target"
	AttrSAMWorkflowNodeAttempts    = "sam.workflow.node.attempts"
	AttrSAMWorkflowNodeExitHandler = "sam.workflow.node.exit_handler"
	AttrSAMWorkflowNodeResumed     = "sam.workflow.node.resumed"
	AttrSAMWorkflowNodePaused      = "sam.workflow.node.paused"
	AttrSAMWorkflowNodeHandedOff   = "sam.workflow.node.handed_off"
	AttrSAMWorkflowNodeCancelled   = "sam.workflow.node.cancelled"
	AttrSAMWorkflowSwitchSelected  = "sam.workflow.switch.selected"
	AttrSAMWorkflowMapIndex        = "sam.workflow.map.index"
	AttrSAMWorkflowMapItemCount    = "sam.workflow.map.item_count"
	AttrSAMWorkflowMapItemsOmitted = "sam.workflow.map.item_spans_omitted"
	AttrSAMWorkflowLoopIteration   = "sam.workflow.loop.iteration"
	AttrSAMWorkflowLoopIterations  = "sam.workflow.loop.iterations"
	AttrSAMWorkflowLoopOmitted     = "sam.workflow.loop.iteration_spans_omitted"
	AttrSAMWorkflowLoopStopReason  = "sam.workflow.loop.stop_reason"
	AttrSAMToolAwaitingApproval    = "sam.tool.awaiting_approval"
)
