// Package cases holds the test cases of checkmuxer's ruleguard rules: each
// line a rule flags has a want comment, and each line it lets be has none.
//
// Only TestRules builds the cases, with the rulecases tag. They are not under
// testdata, which ./... skips: a major dependency update must rewrite their
// imports too, so this file, built without the tag, keeps the package in ./....
package cases
