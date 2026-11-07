package ripple

import (
	"fmt"
	"regexp"
	"strings"
)

// Matcher decides whether a repo-relative, slash-separated path belongs to a target.
type Matcher struct {
	include []*regexp.Regexp
	exclude []*regexp.Regexp
}

// NewMatcher compiles glob patterns. "*" matches any run of characters except
// "/", "?" matches one character except "/", "**" matches any number of path
// segments, and a leading "!" excludes. A pattern without glob characters
// matches that file or everything under that directory.
func NewMatcher(patterns []string) (*Matcher, error) {
	m := &Matcher{}
	for _, p := range patterns {
		negate := strings.HasPrefix(p, "!")
		p = strings.Trim(strings.TrimPrefix(p, "!"), "/")
		if p == "" {
			return nil, fmt.Errorf("empty pattern")
		}
		re, err := globToRegexp(p)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", p, err)
		}
		if negate {
			m.exclude = append(m.exclude, re)
		} else {
			m.include = append(m.include, re)
		}
	}
	return m, nil
}

// Match reports whether path is included and not excluded.
func (m *Matcher) Match(path string) bool {
	return anyMatch(m.include, path) && !anyMatch(m.exclude, path)
}

func anyMatch(res []*regexp.Regexp, path string) bool {
	for _, re := range res {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

func globToRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		c := glob[i]
		switch {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	// Plain paths act as directory prefixes too: "web" matches "web/index.html".
	if !strings.ContainsAny(glob, "*?") {
		b.WriteString("(?:/.*)?")
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
