// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"container/list"
	"slices"
	"strings"
	"sync"

	"github.com/SolaceProducts/solace-agent-mesh/internal/textsafety"
)

const passageCacheMaxBytes = 32 << 20

const (
	stringHeaderBytes = 16
	sliceHeaderBytes  = 24
	cacheEntryBytes   = 96
)

type preparedPassage struct {
	lines  []string
	tokens [][]string
}

func preparePassage(text string) preparedPassage {
	lines := slices.DeleteFunc(nonEmptyLines(withoutHiddenCharacters(text)), textsafety.LooksLikeInstruction)
	tokens := make([][]string, len(lines))
	for i, l := range lines {
		tokens[i] = memoryTokens(l)
	}
	return preparedPassage{lines: lines, tokens: tokens}
}

func (p preparedPassage) bytes(text string) int {
	n := cacheEntryBytes + len(text) + 2*sliceHeaderBytes
	for i, l := range p.lines {
		n += stringHeaderBytes + len(l) + sliceHeaderBytes
		for _, t := range p.tokens[i] {
			n += stringHeaderBytes + len(t)
		}
	}
	return n
}

type passageCacheEntry struct {
	text  string
	prep  preparedPassage
	bytes int
}

type passageCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	recency *list.List
	used    int

	maxBytes int
	prepare  func(string) preparedPassage
}

func newPassageCache(maxBytes int, prepare func(string) preparedPassage) *passageCache {
	return &passageCache{entries: map[string]*list.Element{}, recency: list.New(), maxBytes: maxBytes, prepare: prepare}
}

func (c *passageCache) get(text string) preparedPassage {
	if c == nil {
		return preparePassage(text)
	}
	if prep, ok := c.lookup(text); ok {
		return prep
	}
	text = strings.Clone(text)
	prep := c.prepare(text)
	c.store(text, prep)
	return prep
}

func (c *passageCache) lookup(text string) (preparedPassage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[text]
	if !ok {
		return preparedPassage{}, false
	}
	c.recency.MoveToFront(el)
	return el.Value.(*passageCacheEntry).prep, true
}

func (c *passageCache) store(text string, prep preparedPassage) {
	size := prep.bytes(text)
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[text]; ok {
		return
	}
	c.entries[text] = c.recency.PushFront(&passageCacheEntry{text: text, prep: prep, bytes: size})
	c.used += size
	for c.used > c.maxBytes {
		oldest := c.recency.Back()
		e := oldest.Value.(*passageCacheEntry)
		c.recency.Remove(oldest)
		delete(c.entries, e.text)
		c.used -= e.bytes
	}
}
