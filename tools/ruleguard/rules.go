//go:build ruleguard

// Package gorules holds checkmuxer's ruleguard rules, which golangci-lint's
// gocritic runs; see https://go-ruleguard.github.io/by-example/.
package gorules

import "github.com/quasilyte/go-ruleguard/dsl"

// keyPathCompare refuses == and != on two key paths, constants included:
// two spellings, such as a/./b or a symbolic link, can name one file. Only a
// comparison with "", for a path that isn't set, is let be.
func keyPathCompare(m dsl.Matcher) {
	m.Import("github.com/aucampia/checkmuxer/internal/ghapp")

	m.Match(`$a == $b`, `$a != $b`).
		Where(m["a"].Type.Is("ghapp.KeyPath") && m["b"].Type.Is("ghapp.KeyPath") &&
			m["a"].Text != `""` && m["b"].Text != `""`).
		Report(`compare key paths with SameFile: two spellings can name one file`)
}

// overwriteInPlace refuses writing over a file in place, which a failure
// leaves half written and which writes over what may not be the command's
// own: a file is made with O_EXCL, appended to, or replaced whole.
func overwriteInPlace(m dsl.Matcher) {
	m.Match(`os.WriteFile($*_)`, `os.Create($*_)`).
		Report(`don't overwrite a file in place: make it with O_EXCL, or replace it whole with atomicfile.WriteFile`)

	m.Match(`os.OpenFile($_, $flags, $_)`).
		Where(m["flags"].Text.Matches(`\bO_TRUNC\b`) && !m["flags"].Text.Matches(`\bO_EXCL\b`)).
		Report(`don't overwrite a file in place: make it with O_EXCL, or replace it whole with atomicfile.WriteFile`)

	// The rules above read the flags' spelling, which a name for them hides.
	m.Match(`os.OpenFile($_, $flags, $_)`).
		Where(!m["flags"].Text.Matches(`\bO_[A-Z]+\b`)).
		Report(`spell os.OpenFile's flags out at the call, so whether it truncates can be seen`)
}

// errorText refuses deciding anything from an error's text, which changes
// between versions and callers; use errors.Is or errors.As.
func errorText(m dsl.Matcher) {
	m.Match(`strings.Contains($e.Error(), $_)`, `strings.HasPrefix($e.Error(), $_)`, `strings.HasSuffix($e.Error(), $_)`).
		Where(m["e"].Type.Implements("error")).
		Report(`don't decide from an error's text: use errors.Is or errors.As`)
}

// droppedErrors refuses a list of errors assigned to _, which errcheck's
// check-blank doesn't see.
func droppedErrors(m dsl.Matcher) {
	m.Match(`_ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) []error`)).
		Report(`handle the []error result, or keep it dropped with a //nolint that says why`)

	m.Match(`$_, _ := $f($*_)`, `$_, _ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, []error)`)).
		Report(`handle the []error result, or keep it dropped with a //nolint that says why`)

	m.Match(`$_, $_, _ := $f($*_)`, `$_, $_, _ = $f($*_)`).
		Where(m["f"].Type.Is(`func($*_) ($_, $_, []error)`)).
		Report(`handle the []error result, or keep it dropped with a //nolint that says why`)
}

// uncancellableWait refuses waits that no context can stop: time.Sleep, and
// exec.Command, whose process outlives its caller's cancellation.
func uncancellableWait(m dsl.Matcher) {
	m.Match(`time.Sleep($_)`).
		Report(`a wait can be cancelled: select on time.After and the context's Done`)

	m.Match(`exec.Command($*_)`).
		Report(`a wait can be cancelled: use exec.CommandContext`)
}
