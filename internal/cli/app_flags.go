package cli

import "github.com/aucampia/checkmuxer/internal/values"

// The options that several `github app` commands take, each defined once.
// What differs between commands is filled in with kong's set: tag on the
// embedded struct.

type ownerFlag struct {
	Owner string `cmenv:"CHECKMUXER_APP_OWNER" help:"${ownerHelp}" placeholder:"${ownerPlaceholder}"`
}

type newAppFlags struct {
	Name     string `cmenv:"CHECKMUXER_APP_NAME" help:"The app's name, unique on GitHub. Defaults to checkmuxer-ORG, or to checkmuxer- and a random suffix."`
	KeyStore string `cmenv:"CHECKMUXER_APP_KEY_STORE" exclusive:"keystore" default:"" enum:"${keyStores}" help:"${keyStoreHelp}" placeholder:"${keyStorePlaceholder}"`
	KeyFile  string `exclusive:"keystore" help:"Store the key in a file at PATH, rather than the default path." placeholder:"PATH" type:"path"`
}

type repoFlags struct {
	Repo        values.Repository `cmenv:"CHECKMUXER_APP_REPO" help:"${repoHelp}" placeholder:"OWNER/NAME" exclusive:"target"`
	CurrentRepo bool              `help:"${currentRepoHelp}" exclusive:"target"`
}

type noBrowserFlag struct {
	NoBrowser bool `cmenv:"CHECKMUXER_APP_NO_BROWSER" help:"${noBrowserHelp}"`
}

type applyFlag struct {
	Apply bool `help:"${applyHelp}"`
}

type forgetKeyFlag struct {
	ForgetKey bool `help:"${forgetKeyHelp}"`
}

// downloadDirFlag is where a command waits for a key GitHub generates.
type downloadDirFlag struct {
	DownloadDir string `cmenv:"CHECKMUXER_DOWNLOAD_DIR" nonempty:"" help:"Where the browser saves a new key, for the command to wait for it. Defaults to XDG_DOWNLOAD_DIR, then ~/Downloads." placeholder:"DIR" type:"path"`
}

type importKeyFlag struct {
	ImportKeyFile string `exclusive:"keysource" help:"${keyFileHelp}" placeholder:"PATH" type:"path"`
}
