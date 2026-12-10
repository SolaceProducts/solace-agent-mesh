// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tool

import "testing"

type markerOnlyTool struct {
	BuiltinTool
	memory bool
}

func (m markerOnlyTool) IsAgentMemoryTool() bool { return m.memory }

type wrapperOnlyTool struct {
	BuiltinTool
	wraps bool
}

func (w wrapperOnlyTool) WrapsAgentMemoryTool() bool { return w.wraps }

func TestAToolIsAMemoryToolOnlyWhenItsMarkerOrItsWrappedToolSaysSo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		tool Tool
		want bool
	}{
		{"a marker that says yes", markerOnlyTool{memory: true}, true},
		{"a marker that says no", markerOnlyTool{memory: false}, false},
		{"a wrapper around a memory tool", wrapperOnlyTool{wraps: true}, true},
		{"a wrapper around another tool", wrapperOnlyTool{wraps: false}, false},
		{"a tool with neither", struct{ BuiltinTool }{}, false},
		{"no tool", nil, false},
	}
	for _, tc := range cases {
		if got := IsAgentMemoryTool(tc.tool); got != tc.want {
			t.Errorf("%s: IsAgentMemoryTool = %v, want %v", tc.name, got, tc.want)
		}
	}
}
