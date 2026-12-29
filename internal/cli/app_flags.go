package cli

import "github.com/aucampia/checkmuxer/internal/values"

// The options that several `github app` commands take, each defined once.
// What differs between commands is filled in with kong's set: tag on the
// embedded struct.

type ownerFlag struct {
	Owner string `help:"${ownerHelp}" placeholder:"${ownerPlaceholder}"`
}

type newAppFlags struct {
	Name     string `help:"The app's name, unique on GitHub. Defaults to checkmuxer-ORG, or to checkmuxer- and a random suffix."`
	KeyStore string `default:"" enum:"${keyStores}" help:"${keyStoreHelp}" placeholder:"${keyStorePlaceholder}"`
	KeyFile  string `help:"Store the key in a file at PATH, rather than the default path." placeholder:"PATH" type:"path"`
}

type repoFlags struct {
	Repo        values.Repository `help:"${repoHelp}" placeholder:"OWNER/NAME" exclusive:"target"`
	CurrentRepo bool              `help:"${currentRepoHelp}" exclusive:"target"`
}

type noBrowserFlag struct {
	NoBrowser bool `help:"${noBrowserHelp}"`
}

type applyFlag struct {
	Apply bool `help:"${applyHelp}"`
}

type forgetKeyFlag struct {
	ForgetKey bool `help:"${forgetKeyHelp}"`
}

type importKeyFlag struct {
	ImportKeyFile string `help:"${keyFileHelp}" placeholder:"PATH" type:"path"`
}
