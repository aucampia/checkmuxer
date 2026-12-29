// Package findings parses SARIF and GitLab Code Quality documents, and turns
// their findings into check run annotations and summaries.
package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"strings"
)

// Formats run --findings-format takes.
const (
	SARIF  = "sarif"
	GitLab = "gitlab"
)

// Annotation levels, as the Checks API names them.
const (
	Failure = "failure"
	Warning = "warning"
	Notice  = "notice"
)

// Finding is one result of a tool.
type Finding struct {
	Rule    string
	Level   string
	Message string
	// Location is the file as the tool gave it: a path, or for SARIF a URI.
	Location  string
	StartLine int
	EndLine   int
	StartCol  int
	EndCol    int
}

// ErrNotFormat says the output isn't a document of the format.
var ErrNotFormat = errors.New("not a document of the format")

// Parse reads the findings of a document in format.
func Parse(format string, data []byte) ([]Finding, error) {
	switch format {
	case SARIF:
		return parseSARIF(data)
	case GitLab:
		return parseGitLab(data)
	default:
		return nil, fmt.Errorf("unknown format %q", format)
	}
}

type sarifDoc struct {
	Version string `json:"version"`
	Runs    []struct {
		Results []struct {
			RuleID  string `json:"ruleId"`
			Level   string `json:"level"`
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
			Locations []struct {
				PhysicalLocation struct {
					ArtifactLocation struct {
						URI string `json:"uri"`
					} `json:"artifactLocation"`
					Region struct {
						StartLine   int `json:"startLine"`
						EndLine     int `json:"endLine"`
						StartColumn int `json:"startColumn"`
						EndColumn   int `json:"endColumn"`
					} `json:"region"`
				} `json:"physicalLocation"`
			} `json:"locations"`
		} `json:"results"`
	} `json:"runs"`
}

func parseSARIF(data []byte) ([]Finding, error) {
	var doc sarifDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotFormat, err)
	}

	if doc.Version == "" || doc.Runs == nil {
		return nil, fmt.Errorf("%w: no version or runs", ErrNotFormat)
	}

	var out []Finding

	for _, run := range doc.Runs {
		for _, r := range run.Results {
			f := Finding{Rule: r.RuleID, Level: sarifLevel(r.Level), Message: r.Message.Text}

			if len(r.Locations) > 0 {
				pl := r.Locations[0].PhysicalLocation
				f.Location = pl.ArtifactLocation.URI
				f.StartLine, f.EndLine = pl.Region.StartLine, pl.Region.EndLine
				f.StartCol, f.EndCol = pl.Region.StartColumn, pl.Region.EndColumn
			}

			out = append(out, f)
		}
	}

	return out, nil
}

func sarifLevel(level string) string {
	switch level {
	case "error":
		return Failure
	case "note", "none":
		return Notice
	default:
		return Warning
	}
}

type gitlabIssue struct {
	Description string `json:"description"`
	CheckName   string `json:"check_name"`
	Severity    string `json:"severity"`
	Location    struct {
		Path  string `json:"path"`
		Lines struct {
			Begin int `json:"begin"`
			End   int `json:"end"`
		} `json:"lines"`
		Positions struct {
			Begin struct {
				Line   int `json:"line"`
				Column int `json:"column"`
			} `json:"begin"`
			End struct {
				Line   int `json:"line"`
				Column int `json:"column"`
			} `json:"end"`
		} `json:"positions"`
	} `json:"location"`
}

func parseGitLab(data []byte) ([]Finding, error) {
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("[")) {
		return nil, fmt.Errorf("%w: not a JSON array", ErrNotFormat)
	}

	var issues []gitlabIssue
	if err := json.Unmarshal(trimmed, &issues); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotFormat, err)
	}

	out := make([]Finding, 0, len(issues))

	for _, i := range issues {
		f := Finding{Rule: i.CheckName, Level: gitlabLevel(i.Severity), Message: i.Description, Location: i.Location.Path}

		if p := i.Location.Positions; p.Begin.Line > 0 {
			f.StartLine, f.StartCol, f.EndLine, f.EndCol = p.Begin.Line, p.Begin.Column, p.End.Line, p.End.Column
		} else {
			f.StartLine, f.EndLine = i.Location.Lines.Begin, i.Location.Lines.End
		}

		out = append(out, f)
	}

	return out, nil
}

func gitlabLevel(severity string) string {
	switch severity {
	case "info":
		return Notice
	case "minor":
		return Warning
	default:
		return Failure
	}
}

// Path returns the finding's file relative to workspace, taking a relative
// location from dir, the tool's working directory. It returns false for a
// finding with no file, or one outside the workspace.
func (f Finding) Path(dir, workspace string) (string, bool) {
	loc := f.Location
	if loc == "" {
		return "", false
	}

	if u, err := url.Parse(loc); err == nil {
		if u.Scheme != "" && u.Scheme != "file" {
			return "", false
		}

		loc = u.Path
	}

	if !filepath.IsAbs(loc) {
		loc = filepath.Join(dir, loc)
	}

	rel, err := filepath.Rel(workspace, loc)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}

	return filepath.ToSlash(rel), true
}

// Where is the finding's location for people, as in path:line.
func (f Finding) Where() string {
	switch {
	case f.Location == "":
		return ""
	case f.StartLine > 0:
		return fmt.Sprintf("%s:%d", f.Location, f.StartLine)
	default:
		return f.Location
	}
}

// Count is the findings' tally, as in "3 findings: 1 failure, 2 warning".
func Count(fs []Finding) string {
	if len(fs) == 0 {
		return "No findings."
	}

	n := map[string]int{}
	for _, f := range fs {
		n[f.Level]++
	}

	var parts []string

	for _, level := range []string{Failure, Warning, Notice} {
		if n[level] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n[level], level))
		}
	}

	noun := "findings"
	if len(fs) == 1 {
		noun = "finding"
	}

	return fmt.Sprintf("%d %s: %s.", len(fs), noun, strings.Join(parts, ", "))
}

// List is the first limit findings as a Markdown list of at most maxBytes
// bytes, with a note of how many were left out.
func List(fs []Finding, limit, maxBytes int) string {
	return list(fs, limit, maxBytes, Style{})
}

// Style colours parts of a list of findings. A nil function leaves its
// part as it is.
type Style struct {
	// Level paints s, the text of level.
	Level func(level, s string) string
	// Location paints where a finding is.
	Location func(s string) string
}

// ListStyled is List with no limit on its bytes, with its levels and
// locations painted by style.
func ListStyled(fs []Finding, limit int, style Style) string {
	return list(fs, limit, math.MaxInt, style)
}

func list(fs []Finding, limit, maxBytes int, style Style) string {
	level := func(_, s string) string { return s }
	if style.Level != nil {
		level = style.Level
	}

	location := func(s string) string { return s }
	if style.Location != nil {
		location = style.Location
	}

	var b strings.Builder

	leftOut := func(n int) string { return fmt.Sprintf("- and %d more\n", n) }

	for i, f := range fs {
		var item strings.Builder

		fmt.Fprintf(&item, "- **%s**", level(f.Level, f.Level))

		// A line break would start a job log line, which Actions could read as
		// a command.
		if f.Rule != "" {
			fmt.Fprintf(&item, " `%s`", oneLine(f.Rule))
		}

		if w := f.Where(); w != "" {
			fmt.Fprintf(&item, " %s", location(oneLine(w)))
		}

		fmt.Fprintf(&item, ": %s\n", oneLine(f.Message))

		// Room is kept to say how many the list leaves out.
		room := maxBytes - b.Len()
		if rest := len(fs) - i - 1; rest > 0 {
			room -= len(leftOut(rest))
		}

		text := item.String()
		// A message too long for the list is cut rather than left out with
		// every finding after it.
		if i == 0 && limit > 0 && len(text) > room && room > minItemBytes {
			text = strings.ToValidUTF8(text[:room-len(cutMark)], "") + cutMark
		}

		if i == limit || len(text) > room {
			b.WriteString(leftOut(len(fs) - i))
			break
		}

		b.WriteString(text)
	}

	return b.String()
}

const (
	cutMark = "…\n"
	// minItemBytes is the least room worth cutting an item into.
	minItemBytes = 200
)

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// WithCategory sets each SARIF run's automationDetails.id to category where
// the tool left it out, and puts prefix in front of one the tool gave, so
// code scanning keeps each check's, and each namespace's, alerts apart.
func WithCategory(data []byte, category, prefix string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}

	runs, _ := doc["runs"].([]any)
	for _, r := range runs {
		run, ok := r.(map[string]any)
		if !ok {
			continue
		}

		details, _ := run["automationDetails"].(map[string]any)
		if details == nil {
			details = map[string]any{}
		}

		if id, _ := details["id"].(string); id == "" {
			details["id"] = category
		} else if prefix != "" {
			// CodeQL's, such as /language:go/, start with a slash of their own.
			details["id"] = prefix + strings.TrimPrefix(id, "/")
		}

		run["automationDetails"] = details
	}

	return json.Marshal(doc)
}
