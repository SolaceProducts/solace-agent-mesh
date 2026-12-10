// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type matcher func(content, find string) []span

type span struct{ start, end int }

var matchers = []matcher{exactMatches, unicodeFoldedMatches, trimmedLineMatches}

var matcherKinds = []string{"", "unicode", "whitespace"}

func replaceInContent(content, oldString, newString string, replaceAll bool) (string, int, error) {
	updated, n, _, err := replaceInContentKind(content, oldString, newString, replaceAll)
	return updated, n, err
}

func replaceInContentKind(content, oldString, newString string, replaceAll bool) (string, int, string, error) {
	crlf := strings.Contains(content, "\r\n") && strings.Count(content, "\r\n") == strings.Count(content, "\n")
	if crlf {
		content = strings.ReplaceAll(content, "\r\n", "\n")
		oldString = strings.ReplaceAll(oldString, "\r\n", "\n")
		newString = strings.ReplaceAll(newString, "\r\n", "\n")
	} else if !strings.Contains(content, "\r\n") {
		oldString = strings.ReplaceAll(oldString, "\r\n", "\n")
		newString = strings.ReplaceAll(newString, "\r\n", "\n")
	}
	updated, n, kind, err := replaceLF(content, oldString, newString, replaceAll)
	if err == nil && crlf {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}
	return updated, n, kind, err
}

func replaceLF(content, oldString, newString string, replaceAll bool) (string, int, string, error) {
	if oldString == newString {
		return "", 0, "", fmt.Errorf("old_string and new_string are identical")
	}
	for i, match := range matchers {
		if spans := match(content, oldString); len(spans) > 0 {
			updated, n, err := replaceSpans(content, spans, newString, replaceAll)
			return updated, n, matcherKinds[i], err
		}
	}
	if spans, reindent, mixed := reindentedLineMatches(content, oldString); mixed {
		return "", 0, "", fmt.Errorf("old_string matches %d places at different indentation; add surrounding lines to make it unique", len(spans))
	} else if len(spans) > 0 {
		updated, n, err := replaceSpans(content, spans, reindent(withoutTrailingNewlinesOf(newString, oldString)), replaceAll)
		return updated, n, "indentation", err
	}
	return "", 0, "", fmt.Errorf("old_string not found%s", missHint(content, oldString))
}

func looseMatchNote(kinds map[string]bool) string {
	var parts []string
	if kinds["unicode"] {
		parts = append(parts, "typographic quotes, dashes or spaces were treated as their plain forms")
	}
	if kinds["whitespace"] {
		parts = append(parts, "trailing whitespace differences were ignored")
	}
	if kinds["indentation"] {
		parts = append(parts, "indentation was adjusted to the file's")
	}
	if len(parts) == 0 {
		return ""
	}
	return "; old_string did not match exactly (" + strings.Join(parts, "; ") + "), so check this edit in the changes tool's diff before you report"
}

func replaceSpans(content string, spans []span, newString string, replaceAll bool) (string, int, error) {
	if len(spans) > 1 && !replaceAll {
		return "", 0, fmt.Errorf("old_string matches %d places; add surrounding lines to make it unique, or pass replace_all", len(spans))
	}
	var b strings.Builder
	last := 0
	for _, s := range spans {
		b.WriteString(content[last:s.start])
		b.WriteString(newString)
		last = s.end
	}
	b.WriteString(content[last:])
	return b.String(), len(spans), nil
}

func withoutTrailingNewlinesOf(s, like string) string {
	for n := len(like) - len(strings.TrimRight(like, "\n")); n > 0 && strings.HasSuffix(s, "\n"); n-- {
		s = s[:len(s)-1]
	}
	return s
}

type indentMap func(indent string) (string, bool)

func reindentedLineMatches(content, find string) ([]span, func(string) string, bool) {
	findLines := strings.Split(strings.TrimRight(find, "\n"), "\n")
	lines, offsets := splitLinesWithOffsets(content)
	var out []span
	var shift indentMap
	mixed := false
	for i := 0; i+len(findLines) <= len(lines); i++ {
		window := lines[i : i+len(findLines)]
		if !sameTrimmedLines(window, findLines) {
			continue
		}
		m, ok := consistentIndentMap(window, findLines)
		if !ok {
			continue
		}
		if shift != nil && !sameMapping(shift, m, findLines) {
			mixed = true
		}
		shift = m
		end := offsets[i+len(findLines)-1] + len(window[len(window)-1])
		out = append(out, span{offsets[i], end})
		i += len(findLines) - 1
	}
	if len(out) == 0 {
		return nil, nil, false
	}
	return out, func(s string) string { return reindentLines(s, shift) }, mixed
}

func sameTrimmedLines(fileLines, findLines []string) bool {
	for k, fl := range findLines {
		if strings.TrimSpace(fileLines[k]) != strings.TrimSpace(fl) {
			return false
		}
	}
	return true
}

func leadingSpace(line string) string {
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func consistentIndentMap(fileLines, findLines []string) (indentMap, bool) {
	var pairs [][2]string
	for k, fl := range findLines {
		if strings.TrimSpace(fl) == "" {
			continue
		}
		pairs = append(pairs, [2]string{leadingSpace(fl), leadingSpace(fileLines[k])})
	}
	if len(pairs) == 0 {
		return nil, false
	}
	for _, m := range indentMapCandidates(pairs[0][0], pairs[0][1]) {
		if mapsAll(m, pairs) {
			return m, true
		}
	}
	return nil, false
}

func indentMapCandidates(from, to string) []indentMap {
	var maps []indentMap
	switch {
	case strings.HasSuffix(to, from):
		add := to[:len(to)-len(from)]
		maps = append(maps, func(s string) (string, bool) { return add + s, true })
	case strings.HasSuffix(from, to):
		drop := from[:len(from)-len(to)]
		maps = append(maps, func(s string) (string, bool) {
			rest, ok := strings.CutPrefix(s, drop)
			return rest, ok
		})
	}
	for _, width := range []int{2, 4, 8} {
		spaces := strings.Repeat(" ", width)
		maps = append(maps,
			func(s string) (string, bool) { return swapIndentUnit(s, spaces, "\t") },
			func(s string) (string, bool) { return swapIndentUnit(s, "\t", spaces) },
		)
	}
	return maps
}

func swapIndentUnit(indent, from, to string) (string, bool) {
	n := 0
	for strings.HasPrefix(indent, from) {
		indent = indent[len(from):]
		n++
	}
	if indent != "" {
		return "", false
	}
	return strings.Repeat(to, n), true
}

func mapsAll(m indentMap, pairs [][2]string) bool {
	for _, p := range pairs {
		if got, ok := m(p[0]); !ok || got != p[1] {
			return false
		}
	}
	return true
}

func sameMapping(a, b indentMap, findLines []string) bool {
	for _, fl := range findLines {
		indent := leadingSpace(fl)
		x, okA := a(indent)
		y, okB := b(indent)
		if okA != okB || x != y {
			return false
		}
	}
	return true
}

func reindentLines(s string, m indentMap) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := leadingSpace(line)
		if mapped, ok := m(indent); ok {
			lines[i] = mapped + line[len(indent):]
		}
	}
	return strings.Join(lines, "\n")
}

func exactMatches(content, find string) []span {
	var out []span
	for i := 0; ; {
		j := strings.Index(content[i:], find)
		if j < 0 {
			return out
		}
		out = append(out, span{i + j, i + j + len(find)})
		i += j + len(find)
	}
}

var unicodeFolds = strings.NewReplacer(
	"‘", "'", "’", "'", "“", `"`, "”", `"`,
	"–", "-", "—", "-", " ", " ", "…", "...",
)

func unicodeFoldedMatches(content, find string) []span {
	foldedFind := unicodeFolds.Replace(find)
	if foldedFind == find && unicodeFolds.Replace(content) == content {
		return nil
	}
	folded, origin := foldWithOrigin(content)
	var out []span
	for _, s := range exactMatches(folded, foldedFind) {
		out = append(out, span{origin[s.start], origin[s.end]})
	}
	return out
}

func foldWithOrigin(content string) (string, []int) {
	var b strings.Builder
	origin := make([]int, 0, len(content)+1)
	for i, r := range content {
		rep := unicodeFolds.Replace(string(r))
		for range len(rep) {
			origin = append(origin, i)
		}
		b.WriteString(rep)
	}
	origin = append(origin, len(content))
	return b.String(), origin
}

func trimmedLineMatches(content, find string) []span {
	findLines := strings.Split(strings.TrimRight(find, "\n"), "\n")
	for i := range findLines {
		findLines[i] = strings.TrimRightFunc(findLines[i], unicode.IsSpace)
	}
	lines, offsets := splitLinesWithOffsets(content)
	var out []span
	for i := 0; i+len(findLines) <= len(lines); i++ {
		ok := true
		for k, fl := range findLines {
			if strings.TrimRightFunc(lines[i+k], unicode.IsSpace) != fl {
				ok = false
				break
			}
		}
		if ok {
			end := offsets[i+len(findLines)-1] + len(lines[i+len(findLines)-1])
			out = append(out, span{offsets[i], end})
			i += len(findLines) - 1
		}
	}
	return out
}

func splitLinesWithOffsets(content string) ([]string, []int) {
	lines := strings.Split(content, "\n")
	offsets := make([]int, len(lines))
	pos := 0
	for i, l := range lines {
		offsets[i] = pos
		pos += len(l) + 1
	}
	return lines, offsets
}

func numberedLines(lines []string, at, span int) string {
	start := max(at-3, 0)
	end := min(at+span+2, len(lines))
	end = min(end, start+40)
	var b strings.Builder
	for i := start; i < end; i++ {
		text := strings.TrimSuffix(lines[i], "\r")
		if len(text) > readMaxLineChars {
			cut := readMaxLineChars
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut] + "…"
		}
		fmt.Fprintf(&b, "%d: %s\n", i+1, text)
	}
	return strings.TrimRight(b.String(), "\n")
}

func missHint(content, find string) string {
	first := strings.TrimSpace(strings.SplitN(find, "\n", 2)[0])
	if first == "" {
		return ""
	}
	lines := strings.Split(content, "\n")
	for i, l := range lines {
		if strings.Contains(l, first) {
			return fmt.Sprintf("; its first line appears at line %d, so the lines after it differ. The file there reads:\n%s\ncopy old_string from these lines exactly", i+1, numberedLines(lines, i, strings.Count(strings.TrimRight(find, "\n"), "\n")+1))
		}
	}
	return "; re-read the file, it may have changed"
}
