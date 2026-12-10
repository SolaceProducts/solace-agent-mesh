// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package textsafety

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const Marker = "[REDACTED]"

const redacted = Marker

const SecretKeyWords = `password|passwd|passphrase|pwd|secret|token|signature|authorization|subscription[_-]?key|api[_-]?key|apikey|` +
	`private[_-]?key|account[_-]?key|shared[_-]?access[_-]?key|access[_-]?key|functions[_-]?key|cookie|session[_-]?(?:id|key|token)`

var (
	privateKeyBlock = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)
	privateKeyStart = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*`)
	jsonSecretField = regexp.MustCompile(`(?i)("(?:pass|[a-z0-9_-]*(?:` + SecretKeyWords + `)[a-z0-9_-]*)"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	secretAssign    = regexp.MustCompile(`(?i)\b(pass|[a-z0-9_-]*(?:` + SecretKeyWords + `)[a-z0-9_-]*)(\]?\\?["']?\s*[=:]\s*)` +
		`(\\"(?:[^"\\]|\\[^"])*\\"|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s,;&"'}\[\\][^\s,;&"'}]*)`)
	secretPair        = regexp.MustCompile(`(?i)(\[\s*["'](?:pass|[a-z0-9_-]*(?:` + SecretKeyWords + `)[a-z0-9_-]*)["']\s*,\s*["'])(?:[^"'\\]|\\.)*`)
	curlUser          = regexp.MustCompile(`(?i)(\bcurl\b[^\n]*?\s(?:-u|--user)[\s=]+["']?[^\s:"']+:)[^\s"']+`)
	yamlSecretBlock   = regexp.MustCompile(`(?i)^([ \t]*)(?:-[ \t]+)?(?:pass|[a-z0-9_-]*(?:` + SecretKeyWords + `)[a-z0-9_-]*)[ \t]*:[ \t]*[|>][-+0-9]*[ \t]*$`)
	authScheme        = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{6,}`)
	authHeader        = regexp.MustCompile(`(?i)(\\?["']?\bauthorization\\?["']?\s*[:=]\s*\\?["']?)(?:digest\s+[^\r\n}]*|(?:[A-Za-z][A-Za-z0-9-]*\s+)?[^\s,;"'}\\]+)`)
	bareSignature     = regexp.MustCompile(`(?i)\b(sig|x-amz-signature)=[^\[&\s"'<>()][^&\s"'<>()]*`)
	webURL            = regexp.MustCompile(`(?i)\b(?:https?|wss?)://[^\s"'<>]+`)
	oauthForm         = regexp.MustCompile(`(?i)(?:[^&\s"'=]+=[^&\s"']*&)*grant_type=[^&\s"']+(?:&[^&\s"'=]+=[^&\s"']*)*`)
	credentialPairKey = regexp.MustCompile(`(?i)^(?:sig|key|code|code_verifier|id_token|appid|x-amz-(?:credential|security-token|signature)|` +
		`[a-z0-9_.-]*(?:` + SecretKeyWords + `|credential)[a-z0-9_.-]*|(?:[a-z0-9]+[_.-])*o?auth(?:[_.-][a-z0-9]+)*)$`)
	keptPairKey   = regexp.MustCompile(`(?i)^(?:(?:page|next|continuation)[_-]?token|auth[_-]?(?:type|method|scheme|mode))$`)
	oauthGrantKey = regexp.MustCompile(`(?i)^(?:code|id_token|access_token)$`)
	jwtShape      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}(?:\.[A-Za-z0-9_-]*)?`)
	providerKey   = regexp.MustCompile(`\b(?:sk-(?:proj-|ant-api\d+-|live-|test-)?[A-Za-z0-9_-]{16,}|(?:AKIA|ASIA)[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|xox[abprs]-[A-Za-z0-9-]{10,}|AIza[0-9A-Za-z_-]{35})`)
	urlUserinfo   = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^\s/@]+@`)
	emailAddress  = regexp.MustCompile(`(?i)\b[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}\b`)
	ssnShape      = regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)
	phoneShape    = regexp.MustCompile(`(?:\+\d{1,3}[\s.-]?)?\(?\b\d{3}\)?[\s.-]\d{3}[\s.-]\d{4}\b`)
)

func Redact(s string) string { return redact(s) }

func RedactedSpans(s string) (spans []string, ok bool) {
	clean := redact(s)
	if clean == s && !strings.Contains(s, redacted) {
		return nil, true
	}
	parts := strings.Split(clean, redacted)
	if len(parts) < 2 || !strings.HasPrefix(s, parts[0]) {
		return nil, false
	}
	pos := len(parts[0])
	for k, next := range parts[1:] {
		var end int
		if k == len(parts)-2 {
			if !strings.HasSuffix(s[pos:], next) {
				return nil, false
			}
			end = len(s) - len(next)
		} else {
			idx := strings.Index(s[pos:], next)
			if next == "" || idx < 0 {
				return nil, false
			}
			end = pos + idx
		}
		spans = append(spans, s[pos:end])
		pos = end + len(next)
	}
	var rebuilt strings.Builder
	rebuilt.WriteString(parts[0])
	for k, span := range spans {
		rebuilt.WriteString(span)
		rebuilt.WriteString(parts[k+1])
	}
	if rebuilt.String() != s {
		return nil, false
	}
	return spans, true
}

func redact(s string) string {
	s = privateKeyBlock.ReplaceAllString(s, redacted)
	s = privateKeyStart.ReplaceAllString(s, redacted)
	s = jsonSecretField.ReplaceAllString(s, `$1"`+redacted+`"`)
	s = secretPair.ReplaceAllString(s, `$1`+redacted)
	s = redactYAMLBlocks(s)
	s = redactURLs(s)
	s = oauthForm.ReplaceAllStringFunc(s, maskPairs)
	s = curlUser.ReplaceAllString(s, `$1`+redacted)
	s = bareSignature.ReplaceAllString(s, `$1=`+redacted)
	s = urlUserinfo.ReplaceAllString(s, `$1`+redacted+`@`)
	s = authHeader.ReplaceAllString(s, `$1`+redacted)
	s = secretAssign.ReplaceAllStringFunc(s, redactAssignment)
	s = authScheme.ReplaceAllString(s, `$1$2`+redacted)
	s = jwtShape.ReplaceAllString(s, redacted)
	s = providerKey.ReplaceAllString(s, redacted)
	s = emailAddress.ReplaceAllString(s, redacted)
	s = ssnShape.ReplaceAllString(s, redacted)
	s = phoneShape.ReplaceAllString(s, redacted)
	return s
}

func redactURLs(s string) string {
	matches := webURL.FindAllStringIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if start > 0 && s[start-1] == '(' {
			end = start + firstUnbalancedClose(s[start:end], ')', '(')
		}
		b.WriteString(s[last:start])
		b.WriteString(redactURLQuery(s[start:end]))
		last = end
	}
	b.WriteString(s[last:])
	return b.String()
}

func firstUnbalancedClose(s string, closer, opener byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case opener:
			depth++
		case closer:
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return len(s)
}

func unbalancedClosers(value string) (core, closers string) {
	end := trimmedEnd(value, "")
	return value[:end], value[end:]
}

func trimmedEnd(s, punctuation string) int {
	openParen, closeParen := strings.Count(s, "("), strings.Count(s, ")")
	openSquare, closeSquare := strings.Count(s, "["), strings.Count(s, "]")
	end := len(s)
	for ; end > 0; end-- {
		switch c := s[end-1]; {
		case strings.IndexByte(punctuation, c) >= 0:
		case c == ')' && closeParen > openParen:
			closeParen--
		case c == ']' && closeSquare > openSquare:
			closeSquare--
		default:
			return end
		}
	}
	return end
}

func redactYAMLBlocks(s string) string {
	if !strings.Contains(s, "\n") || !strings.ContainsAny(s, "|>") {
		return s
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		out = append(out, lines[i])
		m := yamlSecretBlock.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if m == nil {
			continue
		}
		indent, j := len(m[1]), i+1
		for j < len(lines) && (strings.TrimSpace(lines[j]) == "" || leadingSpace(lines[j]) > indent) {
			j++
		}
		if j > i+1 {
			out = append(out, strings.Repeat(" ", indent+2)+redacted)
			i = j - 1
		}
	}
	return strings.Join(out, "\n")
}

func leadingSpace(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t"))
}

func redactURLQuery(u string) string {
	core, trailing := splitTrailing(u)
	rest, fragment, hasFragment := strings.Cut(core, "#")
	out, query, hasQuery := strings.Cut(rest, "?")
	if hasQuery {
		out += "?" + maskPairs(query)
	}
	if hasFragment {
		out += "#" + maskPairs(fragment)
	}
	return out + trailing
}

func splitTrailing(u string) (core, trailing string) {
	end := trimmedEnd(u, ".,;:!?")
	return u[:end], u[end:]
}

func maskPairs(list string) string {
	pairs := strings.Split(list, "&")
	grant := slices.ContainsFunc(pairs, func(p string) bool {
		key, _, _ := strings.Cut(p, "=")
		return oauthGrantKey.MatchString(key)
	})
	for i, pair := range pairs {
		key, value, hasValue := strings.Cut(pair, "=")
		switch {
		case !hasValue, strings.HasPrefix(value, redacted), keptPairKey.MatchString(key),
			countKeys.MatchString(key) && numericValue.MatchString(value):
		case credentialPairKey.MatchString(key), grant && strings.EqualFold(key, "state"):
			pairs[i] = key + "=" + redacted
		default:
			pairs[i] = key + "=" + redactNestedURL(value)
		}
	}
	return strings.Join(pairs, "&")
}

func redactNestedURL(value string) string {
	if strings.Contains(value, "://") {
		return redactURLQuery(value)
	}
	decoded, err := url.QueryUnescape(value)
	if err != nil || decoded == value || !strings.Contains(decoded, "://") {
		return value
	}
	if clean := redactURLQuery(decoded); clean != decoded {
		return url.QueryEscape(clean)
	}
	return value
}

var numericValue = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)

var yamlBlockIndicator = regexp.MustCompile(`^[|>][-+0-9]*$`)

func redactAssignment(match string) string {
	m := secretAssign.FindStringSubmatch(match)
	value := m[3]
	switch {
	case countKeys.MatchString(m[1]) && numericValue.MatchString(value), keptPairKey.MatchString(m[1]),
		yamlBlockIndicator.MatchString(value):
		return match
	case strings.HasPrefix(value, `\"`):
		return m[1] + m[2] + `\"` + redacted + `\"`
	case strings.HasPrefix(value, `"`):
		return m[1] + m[2] + `"` + redacted + `"`
	case strings.HasPrefix(value, `'`):
		return m[1] + m[2] + `'` + redacted + `'`
	}
	_, closers := unbalancedClosers(value)
	return m[1] + m[2] + redacted + closers
}

var countKeys = regexp.MustCompile(`(?i)(tokens|token_count|token_usage)$`)

func IsUsageCounterKey(key string) bool { return countKeys.MatchString(key) }
