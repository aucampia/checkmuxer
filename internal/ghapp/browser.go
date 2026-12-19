package ghapp

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/cli/browser"
)

// browserOutput sets cli/browser's output, which is package globals, once,
// so browsers opened from several goroutines only read them.
var browserOutput sync.Once

// OpenBrowser opens url as gh does: with BROWSER, split into words like a
// shell command and run with url as its last argument, when it is set, and
// otherwise with github.com/cli/browser, whose output goes to the stdout
// and stderr of the first call.
func OpenBrowser(ctx context.Context, browserVar, url string, stdout, stderr io.Writer) error {
	if strings.TrimSpace(browserVar) == "" {
		browserOutput.Do(func() {
			//nolint:reassign // cli/browser takes its output only through these globals; set once, before any call reads them.
			browser.Stdout, browser.Stderr = stdout, stderr
		})

		return browser.OpenURL(url)
	}

	words, err := shellWords(browserVar)
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, words[0], append(words[1:], url)...)
	cmd.Stdout, cmd.Stderr = stdout, stderr

	return cmd.Run()
}

// shellWords splits s into words as a shell does, with single and double
// quotes and backslashes, without expanding anything.
func shellWords(s string) ([]string, error) {
	var (
		words  []string
		word   strings.Builder
		inWord bool
		quote  rune
		escape bool
	)

	for _, r := range s {
		switch {
		case escape:
			word.WriteRune(r)

			escape = false
		case quote != 0:
			switch {
			case r == quote:
				quote = 0
			case r == '\\' && quote == '"':
				escape = true
			default:
				word.WriteRune(r)
			}
		case r == '\\':
			escape, inWord = true, true
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, word.String())
				word.Reset()

				inWord = false
			}
		default:
			word.WriteRune(r)

			inWord = true
		}
	}

	if quote != 0 || escape {
		return nil, errors.New("BROWSER has an unfinished quote or escape")
	}

	if inWord {
		words = append(words, word.String())
	}

	if len(words) == 0 {
		return nil, errors.New("BROWSER is empty")
	}

	return words, nil
}
