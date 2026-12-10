// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/indexing/bm25"
	"github.com/SolaceProducts/solace-agent-mesh/internal/textsafety"
)

const PastSessionLimit = 8

const passageMaxChars = 700

const passageHeadMaxChars = 200

type Passage struct {
	SessionID string
	At        time.Time
	Text      string
}

func (h *Handle) PastSessions(ctx context.Context) ([]Watermark, error) {
	if enabled, err := h.stillEnabled(ctx); err != nil || !enabled {
		return nil, err
	}
	sessions, err := h.svc.store.UserSessions(ctx, SessionQuery{
		AgentName: h.agentName, UserID: h.scope.ID, ProjectID: h.project.ID,
		ExcludeSessionID: h.src.SessionID, Limit: PastSessionLimit,
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(sessions, func(w Watermark) bool { return !w.LastSeenAt.After(h.erasedAt) }), nil
}

const (
	zeroWidthNonJoiner = '\u200c'
	zeroWidthJoiner    = '\u200d'
)

func isJoiner(r rune) bool { return r == zeroWidthNonJoiner || r == zeroWidthJoiner }

func withoutHiddenCharacters(text string) string {
	runes := []rune(text)
	out := make([]rune, 0, len(runes))
	for i, r := range runes {
		switch {
		case isJoiner(r):
			if joinsTwoWritingRunes(out, runes[i+1:]) {
				out = append(out, r)
			}
		case textsafety.IsInvisible(r):
		default:
			out = append(out, r)
		}
	}
	return string(out)
}

func joinsTwoWritingRunes(before, after []rune) bool {
	if len(before) == 0 || !isWritingRune(before[len(before)-1]) {
		return false
	}
	for i, next := range after {
		if textsafety.IsInvisible(next) && !isJoiner(next) {
			continue
		}
		if slices.Contains(indicViramas, next) {
			return unicode.IsLetter(before[len(before)-1]) && i+1 < len(after) && unicode.IsLetter(after[i+1])
		}
		return isWritingRune(next) && !unicode.IsMark(next)
	}
	return false
}

var indicViramas = []rune{0x094d, 0x09cd, 0x0a4d, 0x0acd, 0x0b4d, 0x0bcd, 0x0c4d, 0x0ccd, 0x0d4d, 0x0dca}

var emojiSymbols = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x2190, Hi: 0x21ff, Stride: 1},
		{Lo: 0x2300, Hi: 0x23ff, Stride: 1},
		{Lo: 0x25a0, Hi: 0x25ff, Stride: 1},
		{Lo: 0x2600, Hi: 0x27bf, Stride: 1},
		{Lo: 0x2b00, Hi: 0x2bff, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1f000, Hi: 0x1faff, Stride: 1},
	},
}

var blankRenderingMarks = []rune{0x2d7f, 0x16fe4}

func isWritingRune(r rune) bool {
	switch {
	case r < utf8.RuneSelf, slices.Contains(blankRenderingMarks, r):
		return false
	case unicode.IsLetter(r), unicode.IsMark(r):
		return true
	}
	return unicode.Is(emojiSymbols, r) && unicode.IsGraphic(r)
}

func withoutJoiners(text string) string {
	return strings.Map(func(r rune) rune {
		if isJoiner(r) {
			return -1
		}
		return r
	}, text)
}

type passageLine struct {
	passage int
	line    int
}

func (h *Handle) MatchPassages(query string, said []Passage, limit int) []Passage {
	tokens := memoryTokens(withoutJoiners(query))
	if len(tokens) == 0 || limit <= 0 {
		return nil
	}
	said = slices.DeleteFunc(slices.Clone(said), func(p Passage) bool { return !p.At.After(h.erasedAt) })
	lines := make([][]string, len(said))
	var (
		index  []passageLine
		corpus [][]string
	)
	for i, p := range said {
		prep := h.svc.passages.get(p.Text)
		lines[i] = prep.lines
		for j := range prep.lines {
			index = append(index, passageLine{i, j})
		}
		corpus = append(corpus, prep.tokens...)
	}
	if len(corpus) == 0 {
		return nil
	}
	results := bm25.NewIndex(corpus).Search(tokens, len(corpus))
	if len(results) == 0 || results[0].Score <= 0 {
		return nil
	}
	floor := results[0].Score * relativeScoreCut
	var (
		out   []Passage
		taken []passageLine
	)
	for _, r := range results {
		if len(out) == limit || r.Score <= 0 || r.Score < floor {
			break
		}
		at := index[r.DocIndex]
		if slices.ContainsFunc(taken, func(t passageLine) bool { return t.passage == at.passage && abs(t.line-at.line) <= 2 }) {
			continue
		}
		taken = append(taken, at)
		out = append(out, Passage{
			SessionID: said[at.passage].SessionID,
			At:        said[at.passage].At,
			Text:      window(lines[at.passage], at.line),
		})
	}
	return out
}

func window(lines []string, i int) string {
	from, to := max(0, i-1), min(len(lines), i+2)
	text := strings.Join(lines[from:to], "\n")
	if from > 0 {
		text = truncateRunes(lines[0], passageHeadMaxChars) + "\n…\n" + text
	}
	return truncateRunes(text, passageMaxChars)
}

func nonEmptyLines(text string) []string {
	var out []string
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
