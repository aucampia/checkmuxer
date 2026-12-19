package spec

import (
	"regexp"
	"strings"
	"testing"
)

// DocSection is a section of a Markdown doc: its heading, and what is under
// it down to the next heading of any level.
type DocSection struct {
	Level   int
	Heading string
	// Synopsis is the section's first console code block, or empty.
	Synopsis string
	// Items are the section's list items that define terms, at any depth.
	Items []DocItem
}

// DocItem is a list item that defines terms, as in
// "- **`-n`, `--name NAME`**: the check run's name": its label, the text
// before the first colon outside backticks, is backticked terms alone,
// joined by commas or "and" and bolded or not.
type DocItem struct {
	Terms []string
}

var (
	docHeading = regexp.MustCompile(`^(#{1,6}) (.*)$`)
	docItem    = regexp.MustCompile(`^(\s*)- (.*)$`)
	docTerm    = regexp.MustCompile("`([^`]*)`")
	// docLabelGlue is what a label may hold besides its terms.
	docLabelGlue = regexp.MustCompile(`^(?:\s|\*\*|,|\band\b)*$`)
)

// DocSections reads the Markdown doc at path in the repository into its
// sections, in order. Text before the first heading is left out.
func DocSections(t *testing.T, path string) []DocSection {
	t.Helper()

	var (
		sections []DocSection
		fence    string
		block    []string
		item     []string
		indent   int
	)

	flushItem := func() {
		if item != nil && len(sections) > 0 {
			if terms, ok := docItemTerms(strings.Join(item, " ")); ok {
				s := &sections[len(sections)-1]
				s.Items = append(s.Items, DocItem{Terms: terms})
			}
		}

		item = nil
	}

	for line := range strings.SplitSeq(RepoFile(t, path), "\n") {
		if fence != "" {
			if strings.HasPrefix(line, "```") {
				if s := &sections[len(sections)-1]; fence == "console" && s.Synopsis == "" {
					s.Synopsis = strings.Join(block, "\n")
				}

				fence, block = "", nil
			} else {
				block = append(block, line)
			}

			continue
		}

		if lang, ok := strings.CutPrefix(line, "```"); ok {
			flushItem()

			fence = "-"
			if lang != "" {
				fence = lang
			}

			if len(sections) == 0 {
				t.Fatalf("%s: a code block before the first heading", path)
			}

			continue
		}

		if m := docHeading.FindStringSubmatch(line); m != nil {
			flushItem()
			sections = append(sections, DocSection{Level: len(m[1]), Heading: m[2]})

			continue
		}

		if m := docItem.FindStringSubmatch(line); m != nil {
			flushItem()
			item, indent = []string{m[2]}, len(m[1])

			continue
		}

		if item != nil && strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " ")) > indent {
			item = append(item, strings.TrimSpace(line))

			continue
		}

		flushItem()
	}

	flushItem()

	if fence != "" {
		t.Fatalf("%s: a code block that isn't closed", path)
	}

	return sections
}

// docItemTerms returns the terms of a list item's text, and whether its
// label is terms alone.
func docItemTerms(text string) ([]string, bool) {
	quoted := false

	for i, r := range text {
		switch {
		case r == '`':
			quoted = !quoted
		case r == ':' && !quoted:
			label := text[:i]
			if !docLabelGlue.MatchString(docTerm.ReplaceAllString(label, "")) {
				return nil, false
			}

			var terms []string
			for _, m := range docTerm.FindAllStringSubmatch(label, -1) {
				terms = append(terms, m[1])
			}

			return terms, len(terms) > 0
		}
	}

	return nil, false
}
