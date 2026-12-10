// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package harness

import (
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	platstore "github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/pricing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const (
	agentInputCost, agentOutputCost = 30_000, 150_000
	toolInputCost, toolOutputCost   = 10_000, 20_000
)

func uncachedCall(base ledgerCall, prompt, completion, inputCost, outputCost int64) ledgerCall {
	base.tokens = buckets{input: prompt, output: completion}
	base.costs = buckets{input: prompt * inputCost, output: completion * outputCost}
	return base
}

var chatOnTestAgent = ledgerCall{agent: "TestAgent", rootKind: "agent", root: "TestAgent", triggerKind: "chat"}

func toolCallOn(toolName string) ledgerCall {
	call := chatOnTestAgent
	call.tool, call.surface = toolName, spend.SurfaceTool
	return call
}

func describeCalls(toolName string) map[int64]ledgerCall {
	tool := toolCallOn(toolName)
	return map[int64]ledgerCall{
		11: uncachedCall(chatOnTestAgent, 100, 11, agentInputCost, agentOutputCost),
		22: uncachedCall(tool, 200, 22, agentInputCost, agentOutputCost),
		33: uncachedCall(chatOnTestAgent, 300, 33, agentInputCost, agentOutputCost),
	}
}

func TestLedger_DescribeImagesOwnCallIsBookedToTheToolOnTheAgentsModel(t *testing.T) {
	runLedgered(t, "testdata/spend_tool_describe_image.yaml", ledgerSender{}, describeCalls("describe_image"))
}

func TestLedger_DescribeAudiosOwnCallIsBookedToTheToolOnTheAgentsModel(t *testing.T) {
	runLedgered(t, "testdata/spend_tool_describe_audio.yaml", ledgerSender{}, describeCalls("describe_audio"))
}

func TestLedger_DeepResearchPhaseCallsAreBookedToTheToolAndTheReportOnAModelConfigurationTheAgentNeverLoaded(t *testing.T) {
	research := toolCallOn("deep_research")
	report := research
	report.onToolModel = true
	calls := map[int64]ledgerCall{
		11: uncachedCall(chatOnTestAgent, 100, 11, agentInputCost, agentOutputCost),
		77: uncachedCall(report, 700, 77, toolInputCost, toolOutputCost),
		88: uncachedCall(chatOnTestAgent, 800, 88, agentInputCost, agentOutputCost),
	}
	for k := int64(2); k <= 6; k++ {
		calls[11*k] = uncachedCall(research, 100*k, 11*k, agentInputCost, agentOutputCost)
	}

	runLedgeredWith(t, "testdata/spend_tool_deep_research.yaml", ledgerSender{}, calls, ledgerRunOptions{
		toolModel: &platstore.ModelConfiguration{Alias: "research-report-model", Provider: "openai", ModelName: "provider-report-model"},
		toolPrice: pricing.ModelPrice{Input: mustAmount(t, "1"), Output: mustAmount(t, "2")},
	})
}

var mediaModel = platstore.ModelConfiguration{Alias: "media-model", Provider: "openai", ModelName: "provider-media-model"}

func mediaPrice(t *testing.T) pricing.ModelPrice {
	t.Helper()
	return pricing.ModelPrice{Input: mustAmount(t, "1"), Output: mustAmount(t, "2")}
}

func TestLedger_AToolsMediaCallOnAModelConfigurationIsBookedToTheToolAtThatConfigurationsPrice(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
		tool     string
	}{
		{name: "create_image_from_description", scenario: "testdata/spend_tool_create_image.yaml", tool: "create_image_from_description"},
		{name: "transcribe_audio", scenario: "testdata/spend_tool_transcribe_audio.yaml", tool: "transcribe_audio"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			onMediaModel := toolCallOn(tc.tool)
			onMediaModel.onToolModel = true
			calls := map[int64]ledgerCall{
				11: uncachedCall(chatOnTestAgent, 100, 11, agentInputCost, agentOutputCost),
				22: uncachedCall(onMediaModel, 200, 22, toolInputCost, toolOutputCost),
				33: uncachedCall(chatOnTestAgent, 300, 33, agentInputCost, agentOutputCost),
			}
			runLedgeredWith(t, tc.scenario, ledgerSender{}, calls, ledgerRunOptions{
				toolModel: &mediaModel, toolPrice: mediaPrice(t), toolModelOnImageServer: true,
			})
		})
	}
}

func TestLedger_ADescribeToolOnAModelConfigurationIsBookedToTheToolAtThatConfigurationsPrice(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
	}{
		{name: "describe_image", scenario: "testdata/spend_tool_describe_image_model_config.yaml"},
		{name: "describe_audio", scenario: "testdata/spend_tool_describe_audio_model_config.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			onMediaModel := toolCallOn(tc.name)
			onMediaModel.onToolModel = true
			runLedgeredWith(t, tc.scenario, ledgerSender{}, map[int64]ledgerCall{
				11: uncachedCall(chatOnTestAgent, 100, 11, agentInputCost, agentOutputCost),
				22: uncachedCall(onMediaModel, 200, 22, toolInputCost, toolOutputCost),
				33: uncachedCall(chatOnTestAgent, 300, 33, agentInputCost, agentOutputCost),
			}, ledgerRunOptions{toolModel: &mediaModel, toolPrice: mediaPrice(t)})
		})
	}
}

func TestLedger_ADescribeToolsModelThatNamesNoModelConfigurationIsIgnoredForTheAgentsModel(t *testing.T) {
	runLedgeredWith(t, "testdata/spend_tool_describe_audio_unbound_model.yaml", ledgerSender{}, describeCalls("describe_audio"),
		ledgerRunOptions{toolModel: &mediaModel, toolPrice: mediaPrice(t)})
}

func TestLedger_AWorkflowToolNodesMediaCallOnAModelConfigurationIsBookedToTheNodeAtThatConfigurationsPrice(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
		workflow string
		node     string
		tool     string
	}{
		{name: "image generation", scenario: "testdata/spend_workflow_tool_node_image.yaml",
			workflow: "ToolNodeImageWorkflow", node: "draw", tool: "create_image_from_description"},
		{name: "transcription", scenario: "testdata/spend_workflow_tool_node_transcribe.yaml",
			workflow: "ToolNodeTranscribeWorkflow", node: "transcribe", tool: "transcribe_audio"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			onMediaModel := ledgerCall{
				workflow: tc.workflow, node: tc.node, rootKind: "workflow", root: tc.workflow, rootNode: tc.node,
				triggerKind: "chat", surface: spend.SurfaceTool, tool: tc.tool, onToolModel: true,
			}
			runLedgeredWith(t, tc.scenario, ledgerSender{}, map[int64]ledgerCall{
				22: uncachedCall(onMediaModel, 200, 22, toolInputCost, toolOutputCost),
			}, ledgerRunOptions{toolModel: &mediaModel, toolPrice: mediaPrice(t), toolModelOnImageServer: true})
		})
	}
}

func TestLedger_AnImageCallWithItsOwnAPIKeyIsNotBooked(t *testing.T) {
	runLedgered(t, "testdata/spend_tool_create_image_direct.yaml", ledgerSender{}, map[int64]ledgerCall{
		11: uncachedCall(chatOnTestAgent, 100, 11, agentInputCost, agentOutputCost),
		33: uncachedCall(chatOnTestAgent, 300, 33, agentInputCost, agentOutputCost),
	})
}

const meshLimitBelowFiledSpend = 10

func TestBudget_ASpentMeshRefusesAToolsOwnCallAfterTheAgentsCallWasAdmitted(t *testing.T) {
	h := runWithTheMeshSpentDuringTheFirstCall(t, "testdata/spend_tool_budget_stop.yaml", nil)

	if requests := h.llmClient.Recorder().Requests(); len(requests) != 1 {
		t.Errorf("the model received %d requests, want only the agent's admitted call: describe_image's call must be refused at the gate", len(requests))
	}
}

func TestBudget_ASpentMeshRefusesAnImageCallOnAModelConfigurationBeforeTheProvider(t *testing.T) {
	h := runWithTheMeshSpentDuringTheFirstCall(t, "testdata/spend_tool_create_image_budget_stop.yaml", &mediaModel)

	if n := h.imageServer.ImageRequests(); n != 0 {
		t.Errorf("the image provider received %d requests, want none: the call must be refused at the gate", n)
	}
}

func TestBudget_ASpentMeshRefusesAnImageCallWithItsOwnAPIKeyBeforeTheProvider(t *testing.T) {
	h := runWithTheMeshSpentDuringTheFirstCall(t, "testdata/spend_tool_create_image_direct_budget_stop.yaml", nil)

	if n := h.imageServer.ImageRequests(); n != 0 {
		t.Errorf("the image provider received %d requests, want none: the direct call must be refused by the budget check", n)
	}
}

func runWithTheMeshSpentDuringTheFirstCall(t *testing.T, scenarioPath string, toolModel *platstore.ModelConfiguration) *TestHarness {
	t.Helper()
	h, scenario, db := harnessWithFiledMeshSpend(t, scenarioPath, toolModel)
	gate := h.SpendLedger.gate
	if err := gate.Check(""); err != nil {
		t.Fatalf("the mesh was refused before its limit was lowered: %v", err)
	}

	agentCallInFlight := h.llmClient.SetGate(0)
	type runResult struct {
		collected []CollectedEvent
		err       error
	}
	done := make(chan runResult, 1)
	go func() {
		collected, err := h.Run(t.Context())
		done <- runResult{collected, err}
	}()
	select {
	case <-agentCallInFlight:
	case <-time.After(budgetSignalWait):
		t.Fatal("the agent's first call never reached the model")
	}
	spendTheMesh(t, h, db)
	waitForGate(t, gate, "", "lowering the mesh limit did not block the mesh", isExhausted)
	h.llmClient.OpenGate()

	result := <-done
	if result.err != nil {
		t.Fatalf("run: %v", result.err)
	}
	h.AssertEvents(t, result.collected, scenario.ExpectedGatewayOutput)
	return h
}

func TestBudget_ASpentMeshRefusesAWorkflowToolNodesImageCallBeforeTheProvider(t *testing.T) {
	tests := []struct {
		name      string
		scenario  string
		toolModel *platstore.ModelConfiguration
	}{
		{name: "on a model configuration", scenario: "testdata/spend_workflow_tool_node_image_budget_stop.yaml", toolModel: &mediaModel},
		{name: "with the tool's own API key", scenario: "testdata/spend_workflow_tool_node_image_direct_budget_stop.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, scenario, db := harnessWithFiledMeshSpend(t, tc.scenario, tc.toolModel)
			spendTheMesh(t, h, db)
			waitForGate(t, h.SpendLedger.gate, "", "lowering the mesh limit did not block the mesh", isExhausted)

			collected, err := h.Run(t.Context())
			if err != nil {
				t.Fatalf("run: %v", err)
			}

			h.AssertEvents(t, collected, scenario.ExpectedGatewayOutput)
			if n := h.imageServer.ImageRequests(); n != 0 {
				t.Errorf("the image provider received %d requests, want none: the tool node's call must be refused before it", n)
			}
		})
	}
}

func harnessWithFiledMeshSpend(t *testing.T, scenarioPath string, toolModel *platstore.ModelConfiguration) (*TestHarness, *Scenario, *platstore.DB) {
	t.Helper()
	db := platstore.TestDB(t)
	model := seedPricedModel(t, db, "priced-model")
	entry := platstore.SpendLedgerEntry{
		ID: idgen.New(), CompletedTime: time.Now().UnixMilli(), UserSub: new("spend_user@example.com"),
		Surface: "agent", ModelName: new(providerModelName), OutputTokens: 1, Cost: &spend.Cost{Output: meshLimitBelowFiledSpend},
	}
	if _, err := platstore.NewSpendLedgerRepo(db).Insert(t.Context(), []platstore.SpendLedgerEntry{entry}); err != nil {
		t.Fatalf("file spend: %v", err)
	}
	scenario, err := LoadScenario(scenarioPath)
	if err != nil {
		t.Fatalf("load scenario: %v", err)
	}
	h := New(t, scenario)
	t.Cleanup(h.Cleanup)
	h.SpendLedger = &SpendLedger{DB: db, ModelAlias: model.Alias, ModelName: model.ModelName, FlushInterval: governorFlushInterval,
		EnforceBudget: true}
	if toolModel != nil {
		created := createPricedModel(t, db, *toolModel, mediaPrice(t))
		h.SpendLedger.ToolModel, h.SpendLedger.ToolModelOnImageServer = &created, true
	}
	if err = h.Setup(t.Context()); err != nil {
		t.Fatalf("setup: %v", err)
	}
	return h, scenario, db
}

func spendTheMesh(t *testing.T, h *TestHarness, db *platstore.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `UPDATE budgets SET amount = ? WHERE subject_type = 'mesh'`, meshLimitBelowFiledSpend); err != nil {
		t.Fatalf("lower the mesh limit: %v", err)
	}
	topic := a2a.BudgetsChangedTopic("test-ns")
	if err := h.broker.Publish(t.Context(), topic, &broker.Message{Topic: topic}); err != nil {
		t.Fatalf("signal the budget change: %v", err)
	}
}

var (
	speechModel  = platstore.ModelConfiguration{Alias: "media-model", Provider: "gemini", ModelName: "gemini-2.5-flash-preview-tts"}
	chatOnSpeech = ledgerCall{agent: "SpeechToolAgent", rootKind: "agent", root: "SpeechToolAgent", triggerKind: "chat"}
)

func speechToolCallOn(toolName string) ledgerCall {
	call := chatOnSpeech
	call.tool, call.surface, call.onToolModel = toolName, spend.SurfaceTool, true
	return call
}

func TestLedger_ASpeechToolOnAModelConfigurationIsBookedToTheToolAtThatConfigurationsPrice(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
		tool     string
	}{
		{name: "text_to_speech", scenario: "testdata/spend_tool_text_to_speech.yaml", tool: "text_to_speech"},
		{name: "multi_speaker_text_to_speech", scenario: "testdata/spend_tool_multi_speaker_tts.yaml", tool: "multi_speaker_text_to_speech"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rows, _ := runLedgeredWith(t, tc.scenario, ledgerSender{}, map[int64]ledgerCall{
				11: uncachedCall(chatOnSpeech, 100, 11, agentInputCost, agentOutputCost),
				22: uncachedCall(speechToolCallOn(tc.tool), 200, 22, toolInputCost, toolOutputCost),
				33: uncachedCall(chatOnSpeech, 300, 33, agentInputCost, agentOutputCost),
			}, ledgerRunOptions{toolModel: &speechModel, toolPrice: mediaPrice(t), toolModelOnImageServer: true})
			wantAudio := map[int64]int64{22: 22}
			for _, row := range rows {
				if got, want := row.OutputAudioTokens, wantAudio[row.OutputTokens]; (got == nil && want != 0) || (got != nil && *got != want) {
					t.Errorf("row of the %d-token call output audio tokens = %v, want %d (0 meaning not reported)", row.OutputTokens, got, want)
				}
			}
		})
	}
}

func TestLedger_ASpeechCallWithTheToolsOwnKeyIsNotBooked(t *testing.T) {
	runLedgeredWith(t, "testdata/spend_tool_text_to_speech_direct.yaml", ledgerSender{}, map[int64]ledgerCall{
		11: uncachedCall(chatOnSpeech, 100, 11, agentInputCost, agentOutputCost),
		33: uncachedCall(chatOnSpeech, 300, 33, agentInputCost, agentOutputCost),
	}, ledgerRunOptions{toolModel: &speechModel, toolPrice: mediaPrice(t), toolModelOnImageServer: true})
}

func TestBudget_ASpentMeshRefusesASpeechToolsCallBeforeTheProvider(t *testing.T) {
	tests := []struct {
		name     string
		scenario string
	}{
		{name: "on a model configuration", scenario: "testdata/spend_tool_text_to_speech_budget_stop.yaml"},
		{name: "with the tool's own key", scenario: "testdata/spend_tool_text_to_speech_direct_budget_stop.yaml"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := runWithTheMeshSpentDuringTheFirstCall(t, tc.scenario, &speechModel)

			if n := h.imageServer.SpeechRequests(); n != 0 {
				t.Errorf("the speech provider received %d requests, want none: the STR must refuse the call at the budget check", n)
			}
		})
	}
}
