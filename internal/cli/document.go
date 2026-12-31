package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/config"
	"github.com/aucampia/checkmuxer/internal/findings"
	"github.com/aucampia/checkmuxer/internal/runner"
)

// listedProblems is how many unreadable documents a summary names.
const listedProblems = 20

const (
	// maxAnnotationMessage is in bytes. GitHub documents 64 KB, and keeps one
	// byte less.
	maxAnnotationMessage = 65_535
	// maxAnnotationTitle is in characters, as GitHub documents it.
	maxAnnotationTitle = 255
	cutMark            = "…"
)

// document is one document of findings, and what was made of it.
type document struct {
	format string
	// source says where it came from, as in "the output".
	source   string
	fromFile bool
	// uploaded says its SARIF went to code scanning, or was tried.
	uploaded bool
	modTime  time.Time
	// dir is what its relative paths are taken from, or dirErr why that
	// can't be told.
	dir    string
	dirErr error
	raw    []byte
	// err says why it isn't a document of the format, or with lost why it
	// couldn't be kept.
	err      error
	lost     bool
	findings []findings.Finding
}

// parse reads the findings of raw, unless something is wrong with it
// already.
func (d *document) parse() {
	if d.err == nil {
		d.findings, d.err = findings.Parse(d.format, d.raw)
	}
}

// problem says why the document can't be read.
func (d *document) problem() string {
	if d.lost {
		return fmt.Sprintf("%s couldn't be kept: %v", d.source, d.err)
	}

	return fmt.Sprintf("%s isn't %s: %v", d.source, d.format, d.err)
}

// failed says the document fails its check.
func (d *document) failed() bool { return d.err != nil || len(d.findings) > 0 }

// readFile reads the document from the file at path, which counts as not
// written when it is missing, or older than since, as a report left from an
// earlier run is.
func (d *document) readFile(path string, since time.Time, missing, stale string) {
	info, err := os.Stat(path)
	if err == nil {
		d.modTime = info.ModTime()
	}

	switch {
	case errors.Is(err, os.ErrNotExist):
		d.err = errors.New(missing)
	case err != nil:
		d.err = err
	case before(info.ModTime(), since):
		d.err = errors.New(stale)
	case info.Size() > maxDocument:
		d.err = tooLarge()
	default:
		// A pipe has no size to check beforehand.
		d.raw, d.err = readLimited(path)
	}
}

// readLimited reads the file at path, unless it is over maxDocument.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxDocument+1))
	if err == nil && len(raw) > maxDocument {
		return nil, tooLarge()
	}

	return raw, err
}

// before says t is before since, to the second that a file's time is good for.
func before(t, since time.Time) bool { return t.Before(since.Truncate(time.Second)) }

// drop makes the document one that isn't read, for why.
func (d *document) drop(why string) { d.raw, d.findings, d.err = nil, nil, errors.New(why) }

func tooLarge() error { return fmt.Errorf("it is over %d MiB", maxDocument>>20) }

// print lists the document's findings, or why it can't be read, on stderr.
func (d *document) print(env *Env, name string) {
	if d.err != nil {
		fmt.Fprintf(env.Stderr, "checkmuxer: %s: %s\n", name, d.problem())
		return
	}

	fmt.Fprintf(env.Stderr, "%s: %s\n%s", name, findings.Count(d.findings), findings.ListStyled(d.findings, len(d.findings), findingsStyle(env.Err)))
}

// printUnreported is what becomes of a document nothing reports: its
// findings go to stderr, and one that came in on a stream and can't be read
// goes to stdout as it is.
func (d *document) printUnreported(env *Env, name string) {
	d.print(env, name)
	d.printRaw(env, name)
}

// printRaw writes a stream that isn't a document to stdout as it is.
func (d *document) printRaw(env *Env, name string) {
	if d.err != nil && !d.fromFile {
		if len(d.raw) == maxDocument {
			fmt.Fprintf(env.Stderr, "checkmuxer: %s: only the first %d MiB of the output are printed\n", name, maxDocument>>20)
		}

		if _, err := env.Stdout.Write(d.raw); err != nil {
			fmt.Fprintf(env.Stderr, "checkmuxer: %s: could not print the output: %v\n", name, err)
		}
	}
}

// capitalised is s with its first letter in upper case.
func capitalised(s string) string {
	if s == "" {
		return ""
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

// describeOne puts the findings of the document that alone makes a check, or
// the stream that wasn't a document, into the completion, before tailBlock.
func describeOne(completion *checks.Completion, cfg config.Config, d *document, tailBlock string) {
	if d.err != nil {
		completion.Summary = strings.TrimSpace(completion.Summary + " " + capitalised(d.problem()) + ".")
		raw := ""

		if !d.fromFile {
			raw = "The output:\n\n" + tailBlockOf(d.raw, formatTailBytes)
		}

		completion.Text = strings.TrimSpace(raw + tailBlock)

		return
	}

	completion.Summary = strings.TrimSpace(completion.Summary + " " + findings.Count(d.findings))
	completion.Text = strings.TrimSpace(findings.List(d.findings, listedFindings, formatTailBytes) + tailBlock)
	annotate(completion, cfg, []*document{d})
}

// describeSession puts the documents of a check of begin and end into the
// completion, before tailBlock: their count, each that can't be read, the
// list of findings and the tail of the first unreadable one.
func describeSession(completion *checks.Completion, cfg config.Config, docs []*document, tailBlock string) {
	var (
		all    []findings.Finding
		broken []*document
	)

	for _, d := range docs {
		if d.err != nil {
			broken = append(broken, d)
			continue
		}

		all = append(all, d.findings...)
	}

	// "No findings." would read as a pass before why one can't be read.
	if len(all) > 0 || len(broken) == 0 {
		completion.Summary += " " + findings.Count(all)
	}

	// Only the first few are named, so the summary stays within GitHub's limit.
	for i, d := range broken {
		if i == listedProblems {
			completion.Summary += fmt.Sprintf(" %d more can't be read.", len(broken)-i)
			break
		}

		completion.Summary += " " + capitalised(d.problem()) + "."
	}

	list := findings.List(all, listedFindings, formatTailBytes)
	raw := ""

	// The list and the document share formatTailBytes, the document getting
	// at least half when both need more.
	if i := slices.IndexFunc(broken, func(d *document) bool { return len(d.raw) > 0 }); i >= 0 {
		block := func(size int) string {
			return "\n\nThe tail of " + broken[i].source + ":\n\n" + tailBlockOf(broken[i].raw, size)
		}

		size := max(formatTailBytes-len(list), formatTailBytes/2)
		raw = block(size)

		// What surrounds the tail mustn't cut a list that has room.
		// A shorter tail can gain a line saying so, hence the loop.
		for len(list)+len(raw) > formatTailBytes && size > formatTailBytes/2 {
			size = max(size-(len(list)+len(raw)-formatTailBytes), formatTailBytes/2)
			raw = block(size)
		}

		list = findings.List(all, listedFindings, formatTailBytes-len(raw))
	}

	completion.Text = strings.TrimSpace(list + raw + tailBlock)
	annotate(completion, cfg, docs)
}

// tailBlockOf is the tail of data, at most size bytes of it, as a code block.
func tailBlockOf(data []byte, size int) string {
	tail := runner.NewTail(tailLines, size)
	tail.Add(data)

	return checks.CodeBlock(tail.String())
}

// annotate adds an annotation for each finding of the documents that has a
// line in a file of the workspace, up to maxAnnotations in all.
func annotate(completion *checks.Completion, cfg config.Config, docs []*document) {
	for _, d := range docs {
		if d.err != nil {
			continue
		}

		if d.dirErr != nil {
			// Alone, its findings are all there are.
			of := "They"
			if len(docs) > 1 {
				of = "Findings from " + d.source
			}

			note := fmt.Sprintf(" %s aren't annotated, since the working directory can't be read: %v.", of, d.dirErr)
			if !strings.Contains(completion.Summary, note) {
				completion.Summary += note
			}

			continue
		}

		workspace := cfg.Workspace
		if workspace == "" {
			workspace = d.dir
		}

		for _, f := range d.findings {
			path, ok := f.Path(d.dir, workspace)
			if !ok || f.StartLine < 1 {
				continue
			}

			if len(completion.Annotations) == maxAnnotations {
				completion.Summary += fmt.Sprintf(" Only the first %d are annotated.", maxAnnotations)
				return
			}

			completion.Annotations = append(completion.Annotations, checks.Annotation{
				Path: path, StartLine: f.StartLine, EndLine: f.EndLine, StartColumn: f.StartCol, EndColumn: f.EndCol,
				Level: f.Level, Title: cutTitle(f.Rule), Message: annotationMessage(f.Message),
			})
		}
	}
}

// annotationMessage is message as an annotation can show it. GitHub silently
// drops an annotation with a blank message, and the end of a long one.
func annotationMessage(message string) string {
	if strings.TrimSpace(message) == "" {
		return "The tool gave no message."
	}

	if len(message) <= maxAnnotationMessage {
		return message
	}

	return strings.ToValidUTF8(message[:maxAnnotationMessage-len(cutMark)], "") + cutMark
}

// cutTitle is title cut to maxAnnotationTitle characters.
func cutTitle(title string) string {
	if utf8.RuneCountInString(title) <= maxAnnotationTitle {
		return title
	}

	return string([]rune(title)[:maxAnnotationTitle-1]) + cutMark
}

// upload sends the SARIF document of the check run name to code scanning,
// warning of what stops it.
func upload(ctx context.Context, cfg config.Config, log logger, reporter checks.Reporter, name string, d *document, started time.Time) {
	ref := cfg.SARIFRef()
	if ref == "" {
		log.warning(name + ": GITHUB_REF isn't set, so the SARIF isn't uploaded to code scanning")
		return
	}

	failed := func(err error) {
		log.warning(fmt.Sprintf("%s: could not upload the SARIF to code scanning: %v", name, err))
	}

	sarif, err := findings.WithCategory(d.raw, name+"/", cfg.ToolCategoryPrefix())
	if err != nil {
		failed(err)
		return
	}

	if d.dirErr != nil {
		failed(d.dirErr)
		return
	}

	id, err := reporter.UploadSARIF(ctx, checks.Upload{
		SARIF: sarif, Ref: ref, CheckoutURI: (&url.URL{Scheme: "file", Path: d.dir}).String(), ToolName: name, StartedAt: started,
	})
	if err != nil {
		failed(err)
		return
	}

	log.notice(fmt.Sprintf("%s: uploaded the SARIF to code scanning as %s", name, id))
}
