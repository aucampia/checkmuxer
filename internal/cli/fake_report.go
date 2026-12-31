package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

var reportDuration = regexp.MustCompile(`after [0-9][0-9.]*(ns|µs|us|ms|s|m|h)([0-9][0-9.]*(ns|µs|us|ms|s|m|h))*`)

// ranCommand is the command that run ran, which serve has none of.
type ranCommand struct {
	dir         string
	dirName     string
	argv        []string
	exitCode    int
	stepSummary string
}

// The report's model. Values that change from run to run, such as IDs,
// times, durations and the directory's absolute path, are left out or made
// stable, so the report changes only when what checkmuxer reports does.
type fakeReport struct {
	Command      []string            `json:"command,omitempty"`
	Dir          string              `json:"dir,omitempty"`
	ExitCode     *int                `json:"exit_code,omitempty"`
	StepSummary  string              `json:"step_summary,omitempty"`
	CheckRuns    []reportCheckRun    `json:"check_runs"`
	SARIFUploads []reportSARIFUpload `json:"sarif_uploads"`
}

type reportCheckRun struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	HeadSHA     string       `json:"head_sha"`
	Status      string       `json:"status"`
	Conclusion  string       `json:"conclusion"`
	DetailsURL  string       `json:"details_url"`
	StartedAt   string       `json:"started_at"`
	CompletedAt string       `json:"completed_at"`
	Output      reportOutput `json:"output"`
}

type reportOutput struct {
	Title       string                  `json:"title"`
	Summary     string                  `json:"summary"`
	Text        string                  `json:"text"`
	Annotations []githubfake.Annotation `json:"annotations"`
}

type reportSARIFUpload struct {
	CommitSHA   string         `json:"commit_sha"`
	Ref         string         `json:"ref"`
	CheckoutURI string         `json:"checkout_uri"`
	ToolName    string         `json:"tool_name"`
	Results     []reportResult `json:"results"`
}

type reportResult struct {
	RuleID    string `json:"rule_id"`
	Level     string `json:"level"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	Message   string `json:"message"`
}

const setMark = "[set]"

// set shows only whether a value that changes from run to run is set.
func setOrEmpty(value string) string {
	if value == "" || value == "0" {
		return ""
	}

	return setMark
}

func renderReport(format string, ran *ranCommand, runs []githubfake.CheckRun, uploads []githubfake.SARIFUpload) ([]byte, error) {
	report, err := buildReport(ran, runs, uploads)
	if err != nil {
		return nil, err
	}

	if format == formatJSON {
		b, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return nil, err
		}

		return append(b, '\n'), nil
	}

	return []byte(report.markdown()), nil
}

func buildReport(ran *ranCommand, runs []githubfake.CheckRun, uploads []githubfake.SARIFUpload) (*fakeReport, error) {
	dir := "."
	if ran != nil {
		dir = cmp.Or(ran.dir, ".")
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}

	// A command prints the directory's physical path where a symlink leads to
	// it, as with macOS's TMPDIR.
	physical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		physical = abs
	}

	// Either path can be part of the other, so the longer goes first.
	paths := []string{physical, abs}
	slices.SortFunc(paths, func(a, b string) int { return len(b) - len(a) })

	stable := func(s string) string {
		for _, path := range paths {
			s = strings.ReplaceAll(s, path, ".")
		}

		return reportDuration.ReplaceAllString(s, "after [duration]")
	}

	report := &fakeReport{CheckRuns: []reportCheckRun{}, SARIFUploads: []reportSARIFUpload{}}

	if ran != nil {
		report.Command = ran.argv
		report.ExitCode = &ran.exitCode
		report.StepSummary = stableSummary(stable(ran.stepSummary))

		report.Dir = filepath.ToSlash(dir)
		if wd, err := os.Getwd(); err == nil {
			if rel, err := filepath.Rel(wd, abs); err == nil {
				report.Dir = filepath.ToSlash(rel)
			}
		}

		report.Dir = cmp.Or(ran.dirName, report.Dir)
	}

	for _, cr := range runs {
		annotations := make([]githubfake.Annotation, 0, len(cr.Annotations))
		for _, a := range cr.Annotations {
			a.Path, a.Message = stable(a.Path), stable(a.Message)
			annotations = append(annotations, a)
		}

		report.CheckRuns = append(report.CheckRuns, reportCheckRun{
			ID:          setOrEmpty(strconv.FormatInt(cr.ID, 10)),
			Name:        cr.Name,
			HeadSHA:     cr.HeadSHA,
			Status:      cr.Status,
			Conclusion:  cr.Conclusion,
			DetailsURL:  stable(cr.DetailsURL),
			StartedAt:   setOrEmpty(cr.StartedAt),
			CompletedAt: setOrEmpty(cr.CompletedAt),
			Output: reportOutput{
				Title: stable(cr.Output.Title), Summary: stable(cr.Output.Summary), Text: stable(cr.Output.Text),
				Annotations: annotations,
			},
		})
	}

	slices.SortStableFunc(report.CheckRuns, func(a, b reportCheckRun) int {
		return cmp.Or(
			strings.Compare(a.Name, b.Name),
			strings.Compare(a.Conclusion, b.Conclusion),
			strings.Compare(a.Output.Summary, b.Output.Summary),
			strings.Compare(a.Output.Text, b.Output.Text),
		)
	})

	for _, up := range uploads {
		tool, results := sarifResults(up.SARIF)
		for i := range results {
			results[i].Path, results[i].Message = stable(results[i].Path), stable(results[i].Message)
		}

		report.SARIFUploads = append(report.SARIFUploads, reportSARIFUpload{
			CommitSHA:   up.CommitSHA,
			Ref:         up.Ref,
			CheckoutURI: stable(up.CheckoutURI),
			ToolName:    cmp.Or(up.ToolName, tool),
			Results:     results,
		})
	}

	slices.SortStableFunc(report.SARIFUploads, func(a, b reportSARIFUpload) int {
		return cmp.Or(strings.Compare(a.ToolName, b.ToolName), strings.Compare(a.Ref, b.Ref))
	})

	return report, nil
}

var (
	summaryRunURL   = regexp.MustCompile(`/runs/\d+\)`)
	summaryDuration = regexp.MustCompile(` in [0-9][0-9.]*(ns|µs|us|ms|s|m|h)([0-9][0-9.]*(ns|µs|us|ms|s|m|h))*$`)
)

// stableSummary makes the step summary the same from run to run: check run
// IDs in its links and durations become placeholders, and its lists, whose
// order follows when each check run started, are sorted.
func stableSummary(summary string) string {
	lines := strings.Split(summary, "\n")
	for i, line := range lines {
		line = summaryRunURL.ReplaceAllString(line, "/runs/[id])")
		lines[i] = summaryDuration.ReplaceAllString(line, " in [duration]")
	}

	for start := 0; start < len(lines); {
		if !strings.HasPrefix(lines[start], "- ") {
			start++

			continue
		}

		end := start
		for end < len(lines) && strings.HasPrefix(lines[end], "- ") {
			end++
		}

		slices.Sort(lines[start:end])
		start = end
	}

	return strings.Join(lines, "\n")
}

// sarifResults reads the tool's name and the results from a SARIF document.
func sarifResults(sarif []byte) (string, []reportResult) {
	var doc struct {
		Runs []struct {
			Tool struct {
				Driver struct {
					Name string `json:"name"`
				} `json:"driver"`
			} `json:"tool"`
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
							StartLine int `json:"startLine"`
						} `json:"region"`
					} `json:"physicalLocation"`
				} `json:"locations"`
			} `json:"results"`
		} `json:"runs"`
	}

	results := []reportResult{}

	if json.Unmarshal(sarif, &doc) != nil {
		return "", results
	}

	tool := ""

	for _, run := range doc.Runs {
		tool = cmp.Or(tool, run.Tool.Driver.Name)

		for _, r := range run.Results {
			result := reportResult{RuleID: r.RuleID, Level: cmp.Or(r.Level, "warning"), Message: r.Message.Text}
			if len(r.Locations) > 0 {
				loc := r.Locations[0].PhysicalLocation
				result.Path, result.StartLine = loc.ArtifactLocation.URI, loc.Region.StartLine
			}

			results = append(results, result)
		}
	}

	return tool, results
}

// mark is the emoji for a check run's result.
func mark(cr reportCheckRun) string {
	switch {
	case cr.Status != "completed":
		return "⏳"
	case cr.Conclusion == "success":
		return "✅"
	case cr.Conclusion == "failure", cr.Conclusion == "timed_out":
		return "❌"
	case cr.Conclusion == "cancelled":
		return "🚫"
	default:
		return "➖"
	}
}

// tally counts the check runs by result, as in "✅ 2 success, ❌ 1 failure".
func tally(runs []reportCheckRun) string {
	counts := map[string]int{}

	var order []string

	for _, cr := range runs {
		result := mark(cr) + " " + cmp.Or(cr.Conclusion, cr.Status)
		if counts[result] == 0 {
			order = append(order, result)
		}

		counts[result]++
	}

	slices.Sort(order)

	parts := make([]string, 0, len(order))
	for _, result := range order {
		emoji, name, _ := strings.Cut(result, " ")
		parts = append(parts, fmt.Sprintf("%s %d %s", emoji, counts[result], name))
	}

	return cmp.Or(strings.Join(parts, ", "), "none")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

// at names where a finding is, leaving out what it doesn't say.
func at(path string, line int) string {
	switch {
	case path == "" && line == 0:
		return ""
	case path == "":
		return fmt.Sprintf(" at line %d", line)
	case line == 0:
		return fmt.Sprintf(" at `%s`", path)
	default:
		return fmt.Sprintf(" at `%s` line %d", path, line)
	}
}

var (
	lineEndings  = strings.NewReplacer("\r\n", "\n", "\r", "\n")
	backtickRuns = regexp.MustCompile("`{3,}")
)

// finding is a list item's text for a finding: what and where it is, then its
// message. A message of several lines goes into a code block within the item,
// since GitHub shows it as plain text and its lines could read as Markdown.
func finding(what, message string) string {
	message = strings.Trim(lineEndings.Replace(message), "\n")

	switch {
	case strings.TrimSpace(message) == "":
		return what + ": *not set*"
	case !strings.Contains(message, "\n"):
		return what + ": " + message
	}

	fence := "```"
	for _, run := range backtickRuns.FindAllString(message, -1) {
		fence = strings.Repeat("`", max(len(fence), len(run)+1))
	}

	block := fence + "text\n" + message + "\n" + fence

	var b strings.Builder

	b.WriteString(what + ":\n")

	for line := range strings.SplitSeq(block, "\n") {
		b.WriteString("\n")

		if line != "" {
			b.WriteString("  " + line)
		}
	}

	return b.String()
}

func (r *fakeReport) markdown() string {
	var b strings.Builder

	madeRuns := fmt.Sprintf("%d %s: %s", len(r.CheckRuns), plural(len(r.CheckRuns), "check run", "check runs"), tally(r.CheckRuns))

	if r.ExitCode != nil {
		shown := strings.Join(r.Command, " ")
		fmt.Fprintf(&b, "# Check runs for `%s`\n\n", shown)
		fmt.Fprintf(&b, "What checkmuxer reported to the fake GitHub API while `%s` ran in\n`%s`,", shown, r.Dir)
		b.WriteString(" as GitHub would show it. Written by `checkmuxer github fake`;\ndon't edit it by hand.\n\n")
		fmt.Fprintf(&b, "The command exited with code %d, and made %s.\n", *r.ExitCode, madeRuns)
	} else {
		b.WriteString("# Check runs reported to `checkmuxer github fake serve`\n\n")
		b.WriteString("What checkmuxer reported to the fake GitHub API while it served, as GitHub\nwould show it. Don't edit it by hand.\n\n")
		fmt.Fprintf(&b, "It took %s.\n", madeRuns)
	}

	field := func(name, value string) {
		if value == setMark {
			value = "*set*"
		}

		fmt.Fprintf(&b, "- `%s`: %s\n", name, cmp.Or(value, "*not set*"))
	}

	for _, cr := range r.CheckRuns {
		fmt.Fprintf(&b, "\n## %s %s\n\n", mark(cr), cr.Name)
		field("id", cr.ID)
		field("name", "`"+cr.Name+"`")
		field("head_sha", "`"+cr.HeadSHA+"`")
		field("status", cr.Status)
		field("conclusion", cr.Conclusion)
		field("details_url", cr.DetailsURL)
		field("started_at", cr.StartedAt)
		field("completed_at", cr.CompletedAt)
		field("output.title", cr.Output.Title)

		if len(cr.Output.Annotations) == 0 {
			field("output.annotations", "")
		}

		for _, a := range cr.Output.Annotations {
			field("output.annotations[]", finding(a.AnnotationLevel+at(a.Path, a.StartLine), a.Message))
		}

		for _, part := range []struct{ name, value string }{{"output.summary", cr.Output.Summary}, {"output.text", cr.Output.Text}} {
			if part.value == "" {
				field(part.name, "")

				continue
			}

			fmt.Fprintf(&b, "\n`%s`:\n\n%s\n", part.name, strings.TrimRight(part.value, "\n"))
		}

		b.WriteString("\n")
	}

	for _, up := range r.SARIFUploads {
		fmt.Fprintf(&b, "\n## 🔍 Code scanning upload from %s\n\n", cmp.Or(up.ToolName, "an unnamed tool"))
		field("commit_sha", "`"+up.CommitSHA+"`")
		field("ref", "`"+up.Ref+"`")
		field("checkout_uri", up.CheckoutURI)
		field("tool_name", up.ToolName)

		if len(up.Results) == 0 {
			field("results", "")
		}

		for _, res := range up.Results {
			what := res.Level
			if res.RuleID != "" {
				what += " `" + res.RuleID + "`"
			}

			field("results[]", finding(what+at(res.Path, res.StartLine), res.Message))
		}
	}

	if r.StepSummary != "" {
		b.WriteString("\n## 📋 Step summary\n\n")
		b.WriteString("What `checkmuxer finalize` wrote to the job's step summary, its headings a\nlevel down.\n\n")

		for line := range strings.SplitSeq(strings.TrimRight(r.StepSummary, "\n"), "\n") {
			if strings.HasPrefix(line, "#") {
				line = "#" + line
			}

			b.WriteString(line + "\n")
		}
	}

	return strings.TrimRight(b.String(), "\n") + "\n"
}
