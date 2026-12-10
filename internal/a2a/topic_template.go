// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a

import (
	"slices"
	"strings"
)

type TopicTemplate struct {
	Template        string
	StatusUpdate    bool
	CarriesUserData bool
}

func MatchTopicTemplate(topic string) (TopicTemplate, bool) {
	levels := strings.Split(topic, "/")
	for i := range topicPatterns {
		if topicPatterns[i].matches(levels) {
			return topicPatterns[i].result, true
		}
	}
	return TopicTemplate{}, false
}

type topicSegment struct {
	text     string
	variable bool
}

type topicPattern struct {
	segments     []topicSegment
	trailingRest bool
	literals     int
	result       TopicTemplate
}

func (p *topicPattern) matches(levels []string) bool {
	if p.trailingRest {
		return p.matchesWithRest(levels)
	}
	if len(levels) < len(p.segments) {
		return false
	}
	return p.matchesAt(levels, len(levels)-len(p.segments))
}

func (p *topicPattern) matchesWithRest(levels []string) bool {
	for start := 0; start+len(p.segments) < len(levels); start++ {
		if p.matchesAt(levels, start) && !slices.Contains(levels[start+len(p.segments):], "") {
			return true
		}
	}
	return false
}

func (p *topicPattern) matchesAt(levels []string, start int) bool {
	for i, segment := range p.segments {
		level := levels[start+i]
		if segment.variable {
			if level == "" {
				return false
			}
			continue
		}
		if level != segment.text {
			return false
		}
	}
	return true
}

type topicSpec struct {
	suffix       string
	statusUpdate bool
	userData     bool
}

const namespacePlaceholder = "{namespace}"

var topicPatterns = buildTopicPatterns([]topicSpec{
	{suffix: "a2a/v1/discovery/agentcards"},
	{suffix: "a2a/v1/discovery/gatewaycards"},
	{suffix: "sam/v1/discovery/agentcards/request"},
	{suffix: "sam/v1/awe/agents/request"},
	{suffix: "sam/v1/awe/agents/request/reply/{request_id}"},
	{suffix: "sam/v1/awe/agents/changed"},
	{suffix: "sam/v1/awe/status"},
	{suffix: "sam/v1/gateway/rpc/reply/{rpc_id}"},
	{suffix: "sam/v1/gateway/entrypoints/apply"},
	{suffix: "sam/v1/gwe/status"},
	{suffix: "a2a/v1/agent/request/{agent_name}"},
	{suffix: "a2a/v1/gateway/status/{gateway_id}/{task_id}", statusUpdate: true},
	{suffix: "a2a/v1/gateway/response/{gateway_id}/{task_id}"},
	{suffix: "sam/v1/gateway/log/{gateway_id}/{task_id}", statusUpdate: true},
	{suffix: "sam/v1/gateway/stream/task/{gateway_id}/{task_id}", statusUpdate: true},
	{suffix: "a2a/v1/agent/status/{agent_name}/{task_id}", statusUpdate: true},
	{suffix: "a2a/v1/agent/response/{agent_name}/{task_id}"},
	{suffix: "a2a/v1/trust/{component_type}/{component_id}"},
	{suffix: "configuration/model/bootstrap/{model_id}"},
	{suffix: "configuration/model/response/{model_id}/{component_id}"},
	{suffix: "configuration/model/{model_id_or_alias}"},
	{suffix: "sam/v1/control/{method}/apps"},
	{suffix: "sam/v1/control/{method}/apps/{app_name}"},
	{suffix: "sam/v1/control/{method}/apps/{app_name}/{custom_path...}"},
	{suffix: "sam/v1/lifecycle/{component}/{event}"},
	{suffix: "sam/v1/lifecycle/str/state_request"},
	{suffix: "sam/v1/feedback"},
	{suffix: "sam/v1/analytics/ingest/server"},
	{suffix: "sam/v1/analytics/ingest/cli"},
	{suffix: "sam/v1/sync/{category}"},
	{suffix: "sam/events/{category}/{action}"},
	{suffix: "sam/v1/authz/lookup/{gateway_id}"},
	{suffix: "sam/v1/authz/response/{gateway_id}"},
	{suffix: "sam/v1/authz/roles/changed"},
	{suffix: "sam/v1/authz/users/changed"},
	{suffix: "sam/v1/webuiSettings/update"},
	{suffix: "sam/v1/identity/upsert/{gateway_id}"},
	{suffix: "sam/v1/identity/response/{gateway_id}"},
	{suffix: "sam/v1/tool/deployed"},
	{suffix: "sam/v1/notify/request/{user_id}", userData: true},
	{suffix: "sam/v1/schedule/request"},
	{suffix: "sam/v1/schedule/reply/{request_id}"},
	{suffix: "sam/v1/toolauth/register"},
	{suffix: "sam/v1/notify/deliver/{gateway_type}/{request_id}"},
	{suffix: "sam/v1/notify/resolve/{gateway_type}"},
	{suffix: "sam/v1/notify/resolve-reply/{request_id}"},
	{suffix: "sam/v1/notify/inboxCreated"},
	{suffix: "sam/v1/gateway/userEvent"},
	{suffix: "sam/v1/notify/presence/{user_id}", userData: true},
	{suffix: "sam/v1/notify/reply/{request_id}"},
	{suffix: "sam/v1/notify/response/{requester_id}/{request_id}"},
	{suffix: "sam/v1/agent/forward/{agent_name}"},
	{suffix: "sam/v1/workflow/forward/{workflow_name}"},
	{suffix: "sam/v1/workflow/deadline/{workflow_name}/{execution_id}"},
	{suffix: "sam/v1/workflow/wake/{workflow_name}/{execution_id}"},
	{suffix: "sam/v1/governance/spend"},
	{suffix: "sam/v1/governance/budgetState"},
	{suffix: "sam/v1/governance/spendFiled"},
	{suffix: "sam/v1/governance/budgetsChanged"},
	{suffix: "sam/v1/gdk/whatsapp/doorbell/{gateway_id}"},
	{suffix: "a2a/v1/sam_remote_tool/invoke/{tool_name}"},
	{suffix: "a2a/v1/sam_remote_tool/response/{agent_name}/{correlation_id}"},
	{suffix: "a2a/v1/sam_remote_tool/status/{agent_name}/{correlation_id}", statusUpdate: true},
	{suffix: "a2a/v1/sam_remote_tool/init/{tool_name}"},
	{suffix: "a2a/v1/sam_remote_tool/init_request/{tool_name}"},
	{suffix: "a2a/v1/sam_remote_tool/removed/{tool_name}"},
	{suffix: "a2a/v1/sam_remote_tool/failed/{tool_name}"},
	{suffix: "a2a/v1/sam_remote_tool/cancel/{correlation_id}"},
	{suffix: "a2a/v1/sam_skill/init/{skill_name}"},
	{suffix: "a2a/v1/sam_skill/removed/{skill_name}"},
	{suffix: "a2a/v1/sam_skill/init_request"},
})

func buildTopicPatterns(specs []topicSpec) []topicPattern {
	patterns := make([]topicPattern, 0, len(specs))
	for _, spec := range specs {
		patterns = append(patterns, newTopicPattern(spec))
	}
	slices.SortStableFunc(patterns, compareTopicPatternSpecificity)
	return patterns
}

func newTopicPattern(spec topicSpec) topicPattern {
	pattern := topicPattern{
		result: TopicTemplate{
			Template:        namespacePlaceholder + "/" + strings.ReplaceAll(spec.suffix, "...}", "}"),
			StatusUpdate:    spec.statusUpdate,
			CarriesUserData: spec.userData,
		},
	}
	for part := range strings.SplitSeq(spec.suffix, "/") {
		variable := strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}")
		if variable && strings.HasSuffix(part, "...}") {
			pattern.trailingRest = true
		}
		if !variable {
			pattern.literals++
		}
		pattern.segments = append(pattern.segments, topicSegment{text: part, variable: variable})
	}
	if pattern.trailingRest {
		pattern.segments = pattern.segments[:len(pattern.segments)-1]
	}
	return pattern
}

func compareTopicPatternSpecificity(a, b topicPattern) int {
	if a.trailingRest != b.trailingRest {
		if a.trailingRest {
			return -1
		}
		return 1
	}
	if len(a.segments) != len(b.segments) {
		return len(b.segments) - len(a.segments)
	}
	return b.literals - a.literals
}
