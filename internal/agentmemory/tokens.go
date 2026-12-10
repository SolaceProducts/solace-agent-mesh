// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/indexing/bm25"
)

var suffixes = []string{"ations", "ation", "ings", "ing", "edly", "ies", "ied", "ed", "es", "ly", "s"}

const minStemLen = 3

func memoryTokens(text string) []string {
	tokens := bm25.Tokenize(withoutJoiners(text))
	for i, t := range tokens {
		tokens[i] = stem(t)
	}
	return tokens
}

func memoryCorpus(docs []string) [][]string {
	corpus := make([][]string, len(docs))
	for i, d := range docs {
		corpus[i] = memoryTokens(d)
	}
	return corpus
}

func stem(word string) string {
	for _, suf := range suffixes {
		base, ok := strings.CutSuffix(word, suf)
		if !ok || len(base) < minStemLen || (suf == "s" && strings.HasSuffix(base, "s")) {
			continue
		}
		if suf == "ies" || suf == "ied" {
			base += "y"
		}
		word = base
		break
	}
	if n := len(word); n > minStemLen && word[n-1] == word[n-2] && !strings.ContainsRune("aeiouls", rune(word[n-1])) {
		word = word[:n-1]
	}
	if n := len(word); n > minStemLen && word[n-1] == 'e' {
		word = word[:n-1]
	}
	return word
}
