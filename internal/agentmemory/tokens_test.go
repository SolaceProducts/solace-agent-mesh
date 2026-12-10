// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import "testing"

func TestStemJoinsWordFormsAndKeepsShortWordsApart(t *testing.T) {
	t.Parallel()
	for _, same := range [][]string{
		{"bike", "biking", "bikes"},
		{"paint", "painting", "painted", "paints"},
		{"run", "running", "runs"},
		{"adopt", "adopting", "adopted"},
		{"library", "libraries"},
		{"plan", "planned", "planning"},
		{"glass", "glasses"},
	} {
		want := stem(same[0])
		for _, w := range same[1:] {
			if got := stem(w); got != want {
				t.Errorf("stem(%q) = %q, stem(%q) = %q; want the same root", w, got, same[0], want)
			}
		}
	}
	for _, apart := range [][2]string{{"bus", "bu"}, {"king", "kin"}, {"glass", "glas"}} {
		if stem(apart[0]) == apart[1] {
			t.Errorf("stem(%q) = %q; a short or double-s word must keep its shape", apart[0], apart[1])
		}
	}
}
