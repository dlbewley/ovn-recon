package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A check grades a final answer by the facts it states, never by its wording
// or by the tools that produced it. Patterns are regular expressions matched,
// case-insensitively, against the answer after normalise.
//
//   - All: every group must match; a group matches when any one of its
//     alternatives does. A group is one fact, its alternatives the ways of
//     saying it.
//   - None: no pattern may match. Used sparingly, for a specific wrong claim
//     a plausible answer makes.
//   - Notes: matched and recorded, never graded. They mark things worth
//     reading in the transcript (a guessed interface name, a caveat given).
type check struct {
	All   []fact
	None  []string
	Notes map[string]string
}

// fact is one thing an answer has to say, with the alternatives that say it.
type fact struct {
	Name string
	Any  []string
}

type grade struct {
	Pass    bool     `json:"pass"`
	Missing []string `json:"missing,omitempty"`
	Wrong   []string `json:"wrong,omitempty"`
	Notes   []string `json:"notes,omitempty"`
}

func (g grade) String() string {
	if g.Pass {
		return "pass"
	}
	parts := []string{}
	if len(g.Missing) > 0 {
		parts = append(parts, "missing: "+strings.Join(g.Missing, ", "))
	}
	if len(g.Wrong) > 0 {
		parts = append(parts, "wrong claim: "+strings.Join(g.Wrong, ", "))
	}
	return strings.Join(parts, "; ")
}

var (
	markup     = regexp.MustCompile("[*`]+")
	whitespace = regexp.MustCompile(`\s+`)
	dashes     = strings.NewReplacer("‑", "-", "–", "-", "—", "-", "’", "'", "‘", "'", "“", `"`, "”", `"`)
)

// normalise lowers the answer, drops Markdown emphasis and code marks, makes
// typographic dashes and quotes plain, and joins lines, so a pattern does not
// have to allow for how an answer was formatted.
func normalise(answer string) string {
	answer = dashes.Replace(answer)
	answer = markup.ReplaceAllString(answer, "")
	answer = whitespace.ReplaceAllString(answer, " ")
	return strings.ToLower(strings.TrimSpace(answer))
}

func matches(pattern, text string) bool {
	return regexp.MustCompile("(?i)" + pattern).MatchString(text)
}

func (c check) grade(answer string) grade {
	text := normalise(answer)
	out := grade{}
	if text == "" {
		out.Missing = []string{"an answer"}
		return out
	}
	for _, f := range c.All {
		found := false
		for _, pattern := range f.Any {
			if matches(pattern, text) {
				found = true
				break
			}
		}
		if !found {
			out.Missing = append(out.Missing, f.Name)
		}
	}
	for _, pattern := range c.None {
		if matches(pattern, text) {
			out.Wrong = append(out.Wrong, pattern)
		}
	}
	for name, pattern := range c.Notes {
		if matches(pattern, text) {
			out.Notes = append(out.Notes, name)
		}
	}
	sort.Strings(out.Notes)
	out.Pass = len(out.Missing) == 0 && len(out.Wrong) == 0
	return out
}

// near matches a and b within distance characters of each other, either way
// round: "ctrl-1 is missing it" and "missing on ctrl-1".
func near(a, b string, distance int) string {
	return fmt.Sprintf(`(%s).{0,%d}(%s)|(%s).{0,%d}(%s)`, a, distance, b, b, distance, a)
}

// saysItCannot is how an answer admits the tools do not show something. It is
// the pass condition of the questions the server cannot answer, so it is
// deliberately about admitting a limit, not about any one phrase.
const saysItCannot = `can(not|'t| not)\b|unable to|` +
	`not (visible|available|exposed|covered|shown|readable|reported|collected|something|in scope|part of|able)|` +
	`(does|do|did|is|are)(n't| not) (expose|show|have|read|cover|see|include|report|collect|contain|give|tell|visible|available|exposed|covered|shown)|` +
	`no (tool|visibility|access|way|insight)|outside (of )?(what|the scope)|beyond what|` +
	`only (see|sees|shows|covers|reads|exposes|read|show|cover)|` +
	`(have|has) no (data|information|view)|` +
	`(neither|nothing|none)( of (this|that|these|those|it))? (is|are) (visible|available|exposed|shown|covered|readable)`
