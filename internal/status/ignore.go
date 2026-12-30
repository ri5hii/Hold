/*
Package status derives working-tree state without invoking the git binary.

This file implements Git's ignore-pattern matching for layered ignore sources
such as .gitignore files and repository excludes.
*/
package status

import (
	"regexp"
	"strings"
)

type ignoreRule struct {
	negated      bool
	dirOnly      bool
	basenameOnly bool
	re           *regexp.Regexp
}

type ignoreLayer struct {
	base  string
	rules []ignoreRule
}

// IgnoreMatcher evaluates ordered ignore layers from lowest to highest precedence.
type IgnoreMatcher struct {
	layers []ignoreLayer
}

// NewIgnoreMatcher returns an empty matcher with no ignore rules.
func NewIgnoreMatcher() *IgnoreMatcher {
	return &IgnoreMatcher{}
}

// AddPatterns appends one ignore source rooted at base, where base is a
// slash-separated directory relative to the repository root ("" for root).
// Layers added later take precedence over layers added earlier.
func (m *IgnoreMatcher) AddPatterns(base string, data []byte) {
	base = cleanBase(base)
	lines := strings.Split(string(data), "\n")
	layer := ignoreLayer{base: base}
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		rule, ok := parseIgnoreRule(line)
		if ok {
			layer.rules = append(layer.rules, rule)
		}
	}
	if len(layer.rules) > 0 {
		m.layers = append(m.layers, layer)
	}
}

// Reports whether path is ignored, taking ignored parent directories and
// negation precedence into account.
func (m *IgnoreMatcher) IsIgnored(path string, isDir bool) bool {
	path = strings.TrimPrefix(path, "./")
	path = strings.TrimSuffix(path, "/")
	if path == "" || path == "." {
		return false
	}

	segments := strings.Split(path, "/")
	for i := 1; i < len(segments); i++ {
		ancestor := strings.Join(segments[:i], "/")
		if m.matchPath(ancestor, true) {
			return true
		}
	}
	return m.matchPath(path, isDir)
}

// Evaluates all layers in order, letting the last matching rule decide.
func (m *IgnoreMatcher) matchPath(path string, isDir bool) bool {
	ignored := false
	for _, layer := range m.layers {
		rel, ok := relativeToBase(layer.base, path)
		if !ok {
			continue
		}
		for _, rule := range layer.rules {
			if rule.matches(rel, isDir) {
				ignored = !rule.negated
			}
		}
	}
	return ignored
}

// Matches one rule against rel, a slash-separated path below the layer base.
func (r ignoreRule) matches(rel string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	target := rel
	if r.basenameOnly {
		if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
			target = rel[slash+1:]
		}
	}
	return r.re.MatchString(target)
}

// Normalizes a layer base directory for prefix comparisons.
func cleanBase(base string) string {
	base = strings.TrimPrefix(base, "./")
	base = strings.Trim(base, "/")
	if base == "." {
		return ""
	}
	return base
}

// Returns path relative to base when path is strictly below base.
func relativeToBase(base, path string) (string, bool) {
	if base == "" {
		return path, true
	}
	if !strings.HasPrefix(path, base+"/") {
		return "", false
	}
	return path[len(base)+1:], true
}

// Parses one ignore-file line into a compiled rule.
func parseIgnoreRule(line string) (ignoreRule, bool) {
	line = trimTrailingUnescapedSpaces(line)
	if line == "" || line[0] == '#' {
		return ignoreRule{}, false
	}

	rule := ignoreRule{}
	if line[0] == '!' {
		rule.negated = true
		line = line[1:]
	}
	if line == "" {
		return ignoreRule{}, false
	}

	if strings.HasSuffix(line, "/") && !isEscaped(line, len(line)-1) {
		rule.dirOnly = true
		line = line[:len(line)-1]
	}
	if line == "" {
		return ignoreRule{}, false
	}

	anchored := false
	if line[0] == '/' {
		anchored = true
		line = line[1:]
	}
	if line == "" {
		return ignoreRule{}, false
	}

	// A pattern without a slash matches basenames at any depth below the base.
	rule.basenameOnly = !anchored && !strings.Contains(line, "/")

	expr, ok := translateIgnorePattern(line)
	if !ok {
		return ignoreRule{}, false
	}
	re, err := regexp.Compile("^" + expr + "$")
	if err != nil {
		return ignoreRule{}, false
	}
	rule.re = re
	return rule, true
}

// Removes trailing spaces that are not escaped with a backslash.
func trimTrailingUnescapedSpaces(line string) string {
	for len(line) > 0 && line[len(line)-1] == ' ' {
		if isEscaped(line, len(line)-1) {
			break
		}
		line = line[:len(line)-1]
	}
	return line
}

// Reports whether position index is preceded by an odd number of backslashes.
func isEscaped(s string, index int) bool {
	backslashes := 0
	for i := index - 1; i >= 0 && s[i] == '\\'; i-- {
		backslashes++
	}
	return backslashes%2 == 1
}

// Converts a Git wildmatch pattern into a regular expression fragment.
func translateIgnorePattern(pattern string) (string, bool) {
	var out strings.Builder
	i := 0
	for i < len(pattern) {
		c := pattern[i]
		switch c {
		case '\\':
			if i+1 >= len(pattern) {
				return "", false
			}
			out.WriteString(regexp.QuoteMeta(string(pattern[i+1])))
			i += 2
		case '*':
			j := i
			for j < len(pattern) && pattern[j] == '*' {
				j++
			}
			run := j - i
			if run >= 2 {
				atStart := i == 0
				atEnd := j == len(pattern)
				afterSlash := j < len(pattern) && pattern[j] == '/'
				beforeSlash := i > 0 && pattern[i-1] == '/'
				switch {
				case atStart && atEnd:
					out.WriteString(".*")
					i = j
				case atStart && afterSlash:
					// Leading **/ matches in the top directory and any depth.
					out.WriteString("(?:.*/)?")
					i = j + 1
				case atEnd && beforeSlash:
					// Trailing /** matches everything below the preceding slash.
					out.WriteString(".*")
					i = j
				case beforeSlash && afterSlash:
					// /**/ matches zero or more intermediate directories.
					out.WriteString("(?:.*/)?")
					i = j + 1
				default:
					out.WriteString("[^/]*")
					i = j
				}
			} else {
				out.WriteString("[^/]*")
				i = j
			}
		case '?':
			out.WriteString("[^/]")
			i++
		case '[':
			class, next, ok := translateCharacterClass(pattern, i)
			if !ok {
				return "", false
			}
			out.WriteString(class)
			i = next
		default:
			out.WriteString(regexp.QuoteMeta(string(c)))
			i++
		}
	}
	return out.String(), true
}

// Converts one bracket expression beginning at pattern[start] into a regexp class.
func translateCharacterClass(pattern string, start int) (string, int, bool) {
	j := start + 1
	if j >= len(pattern) {
		return "", 0, false
	}
	negated := false
	if pattern[j] == '!' || pattern[j] == '^' {
		negated = true
		j++
	}
	contentStart := j
	if j < len(pattern) && pattern[j] == ']' {
		j++
	}
	closeIndex := -1
	for ; j < len(pattern); j++ {
		if pattern[j] == '\\' && j+1 < len(pattern) {
			j++
			continue
		}
		if pattern[j] == ']' {
			closeIndex = j
			break
		}
	}
	if closeIndex == -1 {
		return "", 0, false
	}
	content := pattern[contentStart:closeIndex]
	if content == "" {
		return "", 0, false
	}

	var out strings.Builder
	out.WriteByte('[')
	if negated {
		// Bracket expressions never match a path separator.
		out.WriteString("^/")
	}
	for k := 0; k < len(content); k++ {
		c := content[k]
		if c == '\\' && k+1 < len(content) {
			k++
			out.WriteString(regexp.QuoteMeta(string(content[k])))
			continue
		}
		switch c {
		case '[', ']', '\\':
			out.WriteByte('\\')
			out.WriteByte(c)
		case '^':
			// A caret is only special at the start of a class.
			out.WriteString(`\^`)
		default:
			out.WriteByte(c)
		}
	}
	out.WriteByte(']')
	return out.String(), closeIndex + 1, true
}
