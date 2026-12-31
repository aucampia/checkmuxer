// Package checks creates and completes check runs, on GitHub or, in a dry
// run, only in the job log.
package checks

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	gh "github.com/google/go-github/v94/github"
)

// Conclusions checkmuxer gives check runs.
const (
	Success   = "success"
	Failure   = "failure"
	Cancelled = "cancelled"
)

const (
	exitSIGHUP  = 129
	exitSIGINT  = 130
	exitSIGTERM = 143
)

// ConclusionOfParts concludes a check made of several parts from their exit
// codes, nil for one that wasn't a number: failure if any part failed other
// than by SIGHUP, SIGINT or SIGTERM, else cancelled if any was, else success.
func ConclusionOfParts(codes []*int) string {
	cancelled := false

	for _, c := range codes {
		switch {
		case c == nil:
			return Failure
		case *c == exitSIGHUP || *c == exitSIGINT || *c == exitSIGTERM:
			cancelled = true
		case *c != 0:
			return Failure
		}
	}

	if cancelled {
		return Cancelled
	}

	return Success
}

// Start describes a check run being created.
type Start struct {
	Name       string
	StartedAt  time.Time
	DetailsURL string
}

// Completion describes how a check run ended.
type Completion struct {
	Name        string
	Conclusion  string
	CompletedAt time.Time
	Title       string
	Summary     string
	Text        string
	// Annotations are sent 50 to a request, the first with the completion.
	Annotations []Annotation
}

// Annotation marks lines of a file in the check run and the diff.
type Annotation struct {
	Path      string
	StartLine int
	EndLine   int
	// StartColumn and EndColumn are 0 when unknown, and only sent when the
	// annotation is on one line, which the Checks API requires.
	StartColumn int
	EndColumn   int
	Level       string
	Title       string
	Message     string
}

// MaxAnnotationsPerRequest is the Checks API's limit.
const MaxAnnotationsPerRequest = 50

// Upload is a SARIF document for code scanning.
type Upload struct {
	SARIF       []byte
	Ref         string
	CheckoutURI string
	ToolName    string
	StartedAt   time.Time
}

// AnnotationsError is what Complete returns when the check run is completed,
// but a later batch of its annotations couldn't be sent.
type AnnotationsError struct{ Err error }

func (e *AnnotationsError) Error() string { return "sending annotations: " + e.Err.Error() }

func (e *AnnotationsError) Unwrap() error { return e.Err }

// Reporter creates and completes check runs.
type Reporter interface {
	Create(ctx context.Context, s Start) (int64, error)
	Complete(ctx context.Context, id int64, c Completion) error
	UploadSARIF(ctx context.Context, u Upload) (string, error)
}

// GitHub reports to the Checks API.
type GitHub struct {
	Client  *gh.Client
	Owner   string
	Repo    string
	HeadSHA string
}

// Create creates an in_progress check run.
func (g GitHub) Create(ctx context.Context, s Start) (int64, error) {
	opts := gh.CreateCheckRunRequest{
		Name:      s.Name,
		HeadSHA:   g.HeadSHA,
		Status:    new("in_progress"),
		StartedAt: &gh.Timestamp{Time: s.StartedAt},
	}
	if s.DetailsURL != "" {
		opts.DetailsURL = new(s.DetailsURL)
	}

	run, _, err := g.Client.Checks.CreateCheckRun(ctx, g.Owner, g.Repo, opts)
	if err != nil {
		return 0, err
	}

	return run.GetID(), nil
}

// Complete completes a check run.
func (g GitHub) Complete(ctx context.Context, id int64, c Completion) error {
	opts := gh.UpdateCheckRunRequest{
		Name:        new(c.Name),
		Status:      new("completed"),
		Conclusion:  new(c.Conclusion),
		CompletedAt: &gh.Timestamp{Time: c.CompletedAt},
		Output: &gh.CheckRunOutput{
			Title:   new(c.Title),
			Summary: new(c.Summary),
		},
	}
	if c.Text != "" {
		opts.Output.Text = new(c.Text)
	}

	batches := batch(c.Annotations)
	if len(batches) > 0 {
		opts.Output.Annotations = batches[0]
	}

	if _, _, err := g.Client.Checks.UpdateCheckRun(ctx, g.Owner, g.Repo, id, opts); err != nil {
		return err
	}

	for _, b := range batches[min(1, len(batches)):] {
		// GitHub clears the text of an output that leaves it out.
		output := *opts.Output
		output.Annotations = b
		more := gh.UpdateCheckRunRequest{Name: new(c.Name), Output: &output}
		if _, _, err := g.Client.Checks.UpdateCheckRun(ctx, g.Owner, g.Repo, id, more); err != nil {
			return &AnnotationsError{err}
		}
	}

	return nil
}

func batch(as []Annotation) [][]*gh.CheckRunAnnotation {
	var out [][]*gh.CheckRunAnnotation

	for i, a := range as {
		if i%MaxAnnotationsPerRequest == 0 {
			out = append(out, nil)
		}

		ann := &gh.CheckRunAnnotation{
			Path:            new(a.Path),
			StartLine:       new(a.StartLine),
			EndLine:         new(max(a.EndLine, a.StartLine)),
			AnnotationLevel: new(a.Level),
			Message:         new(a.Message),
		}
		if a.Title != "" {
			ann.Title = new(a.Title)
		}

		if a.StartColumn > 0 && a.EndColumn >= a.StartColumn && a.EndLine <= a.StartLine {
			ann.StartColumn, ann.EndColumn = new(a.StartColumn), new(a.EndColumn)
		}

		out[len(out)-1] = append(out[len(out)-1], ann)
	}

	return out
}

// UploadSARIF uploads SARIF to code scanning, gzipped and base64 encoded as
// the API takes it, and returns the upload's id.
func (g GitHub) UploadSARIF(ctx context.Context, u Upload) (string, error) {
	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(u.SARIF); err != nil {
		return "", err
	}

	if err := zw.Close(); err != nil {
		return "", err
	}

	body := gh.SarifAnalysis{
		CommitSHA: g.HeadSHA,
		Ref:       u.Ref,
		Sarif:     base64.StdEncoding.EncodeToString(buf.Bytes()),
		StartedAt: &gh.Timestamp{Time: u.StartedAt},
	}
	if u.CheckoutURI != "" {
		body.CheckoutURI = new(u.CheckoutURI)
	}

	if u.ToolName != "" {
		body.ToolName = new(u.ToolName)
	}

	id, _, err := g.Client.CodeScanning.UploadSarif(ctx, g.Owner, g.Repo, body)
	if err != nil {
		return "", err
	}

	return id.GetID(), nil
}

// DryRun logs each call instead of making it, and hands out made-up ids so
// the rest of checkmuxer runs as it would.
type DryRun struct {
	Log func(string)

	next atomic.Int64
}

// Create logs the create.
func (d *DryRun) Create(_ context.Context, s Start) (int64, error) {
	id := d.next.Add(1)
	d.Log(fmt.Sprintf("DRY RUN: would create check run %q (id %d), in_progress", s.Name, id))

	return id, nil
}

// Complete logs the completion.
func (d *DryRun) Complete(_ context.Context, id int64, c Completion) error {
	d.Log(fmt.Sprintf("DRY RUN: would complete check run %q (id %d) as %s, with %d annotations: %s",
		c.Name, id, c.Conclusion, len(c.Annotations), c.Summary))

	return nil
}

// UploadSARIF logs the upload.
func (d *DryRun) UploadSARIF(_ context.Context, u Upload) (string, error) {
	d.Log(fmt.Sprintf("DRY RUN: would upload %d bytes of SARIF for %q to code scanning, for %s", len(u.SARIF), u.ToolName, u.Ref))
	return "dry-run", nil
}

// CodeBlock fences text as a Markdown code block, with a fence longer than
// any run of backticks in it.
func CodeBlock(text string) string {
	longest, run := 0, 0

	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}

	fence := strings.Repeat("`", max(3, longest+1))

	return fence + "\n" + strings.TrimRight(text, "\n") + "\n" + fence
}
