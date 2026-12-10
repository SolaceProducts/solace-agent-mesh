// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package a2a

const SyncCategoryState = "state"

func STRStateRequestTopic(namespace string) string {
	return LifecycleTopic(namespace, "str", "state_request")
}

type STRStateRequest struct {
	Component string `json:"component"`
	RequestID string `json:"requestId"`
}

type STRState struct {
	MessageID string      `json:"messageId"`
	RequestID string      `json:"requestId,omitempty"`
	Toolsets  []STRBundle `json:"toolsets"`
	Skills    []STRBundle `json:"skills"`
	GoneTools []string    `json:"goneTools"`
}

type STRBundle struct {
	Name         string `json:"name"`
	UploadNumber int    `json:"uploadNumber"`
	ContentHash  string `json:"contentHash,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
	CopyPending  bool   `json:"copyPending,omitempty"`
	BuiltIn      bool   `json:"builtIn,omitempty"`
}
