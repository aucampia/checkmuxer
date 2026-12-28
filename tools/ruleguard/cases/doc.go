// Package cases holds the test cases of checkmuxer's ruleguard rules, in files
// that only TestRules builds, with the rulecases tag. It is not under testdata,
// which ./... skips: a major dependency update must rewrite the cases' imports
// too, so this file, built without the tag, keeps the package in ./....
package cases
