// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"reflect"
	"sort"
	"testing"
)

func TestApplyJSONPath_MixedBracketListReturnsSlice(t *testing.T) {
	data := map[string]any{"items": []any{"a", "b", "c"}}

	cases := map[string][]any{
		`$.items[0:1,2]`: {"a", "c"},
		`$.items[*,0]`:   {"a", "b", "c", "a"},
		`$.items[2,0:2]`: {"c", "a", "b"},
	}
	for path, want := range cases {
		got, err := ApplyJSONPath(data, path)
		if err != nil {
			t.Fatalf("ApplyJSONPath(%q): %v", path, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ApplyJSONPath(%q) = %#v, want %#v", path, got, want)
		}
	}

	got, err := ApplyJSONPath(data, `$.items[5:6,9]`)
	if err != nil {
		t.Fatalf("ApplyJSONPath with no match: %v", err)
	}
	if matches, ok := got.([]any); !ok || len(matches) != 0 {
		t.Errorf("no-match mixed list = %#v, want empty []any", got)
	}
}

func TestApplyJSONPath_DescentAfterWildcardFindsAllMatches(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{"id": int64(1), "sub": map[string]any{"id": int64(2)}},
			map[string]any{"id": int64(3)},
			map[string]any{"sub": []any{map[string]any{"id": int64(4)}}},
		},
	}

	got, err := ApplyJSONPath(data, `$.items[*]..id`)
	if err != nil {
		t.Fatalf("ApplyJSONPath: %v", err)
	}
	matches, ok := got.([]any)
	if !ok {
		t.Fatalf("descent result = %T, want []any", got)
	}
	var ids []int
	for _, m := range matches {
		ids = append(ids, int(m.(int64)))
	}
	sort.Ints(ids)
	if !reflect.DeepEqual(ids, []int{1, 2, 3, 4}) {
		t.Errorf("descent ids = %v, want [1 2 3 4]", ids)
	}
}

func TestApplyJSONPath_IllTypedFilterReturnsError(t *testing.T) {
	data := map[string]any{"items": []any{map[string]any{"a": "x"}}}

	for _, path := range []string{
		`$.items[?2]`,
		`$.items[?!(1)]`,
		`$.items[?length(@.a)]`,
		`$.items[?length(@.a,@.a)==1]`,
		`$.items[?(@.a ==`,
		`$.items[?count(1)==1]`,
		`$.items[?length(@.*)==1]`,
		`$.items[?@.a==01]`,
		`$.items[?@.a==1.]`,
		`$.items[9007199254740993]`,
		"$['a\x01b']",
		`$['\ud800']`,
		`$.items[?@.a==1e999]`,
	} {
		got, err := ApplyJSONPath(data, path)
		if err == nil {
			t.Errorf("ApplyJSONPath(%q) = %#v, want an error", path, got)
		}
	}
}

func TestApplyJSONPath_FilterCountOfRootQueryUsesDocumentRoot(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{"id": int64(1)},
			map[string]any{"id": int64(2)},
			map[string]any{"id": int64(3)},
		},
	}

	got, err := ApplyJSONPath(data, `$.items[?count($.items[*])==3]`)
	if err != nil {
		t.Fatalf("ApplyJSONPath: %v", err)
	}
	matches, ok := got.([]any)
	if !ok {
		t.Fatalf("filter result = %T, want []any", got)
	}
	var ids []int
	for _, m := range matches {
		ids = append(ids, int(m.(map[string]any)["id"].(int64)))
	}
	sort.Ints(ids)
	if !reflect.DeepEqual(ids, []int{1, 2, 3}) {
		t.Errorf("matched ids = %v, want [1 2 3]", ids)
	}
}

func TestApplyJSONPath_MatchAndSearchFiltersSelectItems(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{"id": int64(1), "name": "abc", "p": "a"},
			map[string]any{"id": int64(2), "name": "xbz", "p": "b"},
			map[string]any{"id": int64(3), "name": "abd", "p": "x"},
		},
	}

	cases := map[string][]int64{
		`$.items[?match(@.name, 'ab.')]`:      {1, 3},
		`$.items[?search(@.name, 'b')]`:       {1, 2, 3},
		`$.items[?match(@.name, @.p + '..')]`: {1},
		`$.items[?search(@.name, @.p + 'z')]`: {2},
	}
	for path, want := range cases {
		got, err := ApplyJSONPath(data, path)
		if err != nil {
			t.Fatalf("ApplyJSONPath(%q): %v", path, err)
		}
		matches, ok := got.([]any)
		if !ok {
			t.Fatalf("ApplyJSONPath(%q) = %T, want []any", path, got)
		}
		var ids []int64
		for _, m := range matches {
			ids = append(ids, m.(map[string]any)["id"].(int64))
		}
		if !reflect.DeepEqual(ids, want) {
			t.Errorf("ApplyJSONPath(%q) ids = %v, want %v", path, ids, want)
		}
	}
}

func TestApplyJSONPath_FilterAndBindsTighterThanOr(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{"id": int64(1), "a": int64(1), "b": int64(0), "c": int64(0)},
			map[string]any{"id": int64(2), "a": int64(0), "b": int64(2), "c": int64(3)},
			map[string]any{"id": int64(3), "a": int64(0), "b": int64(2), "c": int64(0)},
		},
	}

	got, err := ApplyJSONPath(data, `$.items[?(@.a == 1 || @.b == 2 && @.c == 3)]`)
	if err != nil {
		t.Fatalf("ApplyJSONPath: %v", err)
	}
	matches, ok := got.([]any)
	if !ok {
		t.Fatalf("filter result = %T, want []any", got)
	}
	var ids []int64
	for _, m := range matches {
		ids = append(ids, m.(map[string]any)["id"].(int64))
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Errorf("matched ids = %v, want [1 2]", ids)
	}
}

func TestApplyJSONPath_SingleFilterMatchStaysSlice(t *testing.T) {
	data := map[string]any{
		"items": []any{
			map[string]any{"name": "x"},
			map[string]any{"name": "y"},
		},
	}

	got, err := ApplyJSONPath(data, `$.items[?(@.name == 'y')]`)
	if err != nil {
		t.Fatalf("ApplyJSONPath: %v", err)
	}
	matches, ok := got.([]any)
	if !ok || len(matches) != 1 {
		t.Fatalf("filter result = %#v, want one-element []any", got)
	}
}

func TestApplyJSONPath_PlainPathReturnsNode(t *testing.T) {
	data := map[string]any{"a": map[string]any{"b": "v"}}

	got, err := ApplyJSONPath(data, `$.a.b`)
	if err != nil {
		t.Fatalf("ApplyJSONPath: %v", err)
	}
	if got != "v" {
		t.Errorf("got %#v, want \"v\"", got)
	}
	if _, err := ApplyJSONPath(data, `$.a.missing`); err == nil {
		t.Error("expected an error for a path with no match")
	}
}
