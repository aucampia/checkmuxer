package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/colour"
	"github.com/aucampia/checkmuxer/internal/setup"
)

const (
	// GitHub's manifest codes last an hour.
	setupTimeout = time.Hour
	suffixBytes  = 3
)

// GitHubCmd is `checkmuxer github`.
type GitHubCmd struct {
	App  GitHubAppCmd  `cmd:"" help:"Manage checkmuxer's GitHub App."`
	Fake GitHubFakeCmd `cmd:"" help:"Try checkmuxer against a fake GitHub API, which logs what it gets and reports what it would show."`
}

// GitHubAppCmd is `checkmuxer github app`.
type GitHubAppCmd struct {
	Setup GitHubAppSetupCmd `cmd:"" help:"Register a GitHub App for checkmuxer, and print the commands that give repositories its credentials."`
}

// GitHubAppSetupCmd is `checkmuxer github app setup`.
type GitHubAppSetupCmd struct {
	Org       string   `help:"Register the app for this organization rather than for you."`
	Name      string   `help:"The app's name, unique on GitHub. Defaults to checkmuxer-ORG, or to checkmuxer- and a random suffix."`
	Repo      []string `help:"A repository, OWNER/NAME, to give the app's credentials. Repeatable."                                      placeholder:"OWNER/NAME"`
	KeyFile   string   `help:"Where to write the app's private key. Defaults to the config directory's checkmuxer/SLUG.private-key.pem." type:"path"`
	NoBrowser bool     `help:"Print the URL to open, without opening a browser."`
	Apply     bool     `help:"Run the gh commands rather than only printing them."`
}

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// Validate implements kong's validation hook.
func (c *GitHubAppSetupCmd) Validate() error {
	for _, r := range c.Repo {
		if !repoPattern.MatchString(r) {
			return fmt.Errorf("--repo %q isn't OWNER/NAME", r)
		}
	}

	if c.Apply && len(c.Repo) == 0 {
		return errors.New("--apply needs at least one --repo")
	}

	return nil
}

// Run implements the command.
func (c *GitHubAppSetupCmd) Run(env *Env) error {
	cfg, _ := loadConfig(env)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()

	name, err := c.appName()
	if err != nil {
		return err
	}

	if c.KeyFile != "" {
		if _, err := os.Lstat(c.KeyFile); err == nil {
			return fmt.Errorf("writing the private key: %s already exists", c.KeyFile)
		}
	}

	flow := &setup.Flow{ServerURL: cfg.ServerURL, APIURL: cfg.APIURL, Org: c.Org, Name: name}

	start, err := flow.Listen(ctx)
	if err != nil {
		return err
	}

	fmt.Fprintf(env.Stderr, "Open %s to register the GitHub App %s on GitHub.\n", env.Err.Notice(start), env.Err.Bold(name))

	if !c.NoBrowser {
		if err := openBrowser(start); err != nil {
			fmt.Fprintln(env.Stderr, env.Err.Warning(fmt.Sprintf("Couldn't open a browser (%v); open the URL yourself.", err)))
		}
	}

	app, err := flow.Wait(ctx)
	if err != nil {
		return err
	}

	keyFile, err := c.keyFile(env, app.Slug)
	if err != nil {
		return err
	}

	if err := writeKey(keyFile, app.PEM); err != nil {
		settings := cfg.ServerURL + "/settings/apps/" + app.Slug
		if c.Org != "" {
			settings = cfg.ServerURL + "/organizations/" + c.Org + "/settings/apps/" + app.Slug
		}

		return fmt.Errorf("%w; generate a new key on %s", err, settings)
	}

	cmds := c.ghCommands(app.ClientID)
	c.report(env.Stdout, env.Out, cfg.ServerURL, app, keyFile, cmds)

	if !c.Apply {
		return nil
	}

	for _, cmd := range cmds {
		if err := runGH(ctx, env, cmd, keyFile); err != nil {
			return err
		}
	}

	return nil
}

func (c *GitHubAppSetupCmd) appName() (string, error) {
	switch {
	case c.Name != "":
		return c.Name, nil
	case c.Org != "":
		return "checkmuxer-" + c.Org, nil
	}

	buf := make([]byte, suffixBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return "checkmuxer-" + hex.EncodeToString(buf), nil
}

func (c *GitHubAppSetupCmd) keyFile(env *Env, slug string) (string, error) {
	if c.KeyFile != "" {
		return c.KeyFile, nil
	}

	dir, _ := env.Lookup("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := env.Lookup("HOME")
		if home == "" {
			return "", errors.New("neither XDG_CONFIG_HOME nor HOME is set; give --key-file")
		}

		dir = filepath.Join(home, ".config")
	}

	return filepath.Join(dir, "checkmuxer", slug+".private-key.pem"), nil
}

// writeKey writes the key readable by its owner alone, and never over a
// file that is already there.
func writeKey(path, pem string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	if _, err := f.WriteString(pem); err != nil {
		_ = f.Close()
		return fmt.Errorf("writing the private key: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("writing the private key: %w", err)
	}

	return nil
}

// ghCommand is one gh command; stdinKey says it reads the key on stdin.
type ghCommand struct {
	args     []string
	stdinKey bool
}

func (c *GitHubAppSetupCmd) ghCommands(clientID string) []ghCommand {
	repos := c.Repo
	if len(repos) == 0 {
		repos = []string{"OWNER/NAME"}
	}

	cmds := make([]ghCommand, 0, 2*len(repos))

	for _, r := range repos {
		cmds = append(cmds,
			ghCommand{args: []string{"gh", "variable", "set", "CHECKMUXER_APP_CLIENT_ID", "--repo", r, "--body", clientID}},
			ghCommand{args: []string{"gh", "secret", "set", "CHECKMUXER_APP_PRIVATE_KEY", "--repo", r}, stdinKey: true},
		)
	}

	return cmds
}

func (cmd ghCommand) String(keyFile string) string {
	quoted := make([]string, len(cmd.args))
	for i, a := range cmd.args {
		quoted[i] = shellWord(a)
	}

	s := strings.Join(quoted, " ")
	if cmd.stdinKey {
		s += " < " + shellWord(keyFile)
	}

	return s
}

func (c *GitHubAppSetupCmd) report(w io.Writer, p colour.Painter, serverURL string, app setup.App, keyFile string, cmds []ghCommand) {
	fmt.Fprintf(w, "Registered the GitHub App %s, client id %s.\n", p.Bold(app.Slug), p.Bold(app.ClientID))
	fmt.Fprintf(w, "Wrote its private key to %s.\n\n", p.Notice(keyFile))
	fmt.Fprintf(w, "Install it on the repositories that report:\n\n  %s\n\n", p.Notice(serverURL+"/apps/"+app.Slug+"/installations/new"))

	switch {
	case c.Apply:
		fmt.Fprint(w, "Giving each repository its credentials:\n\n")
	case len(c.Repo) == 0:
		fmt.Fprint(w, "Give each repository its credentials, with OWNER/NAME replaced by the repository:\n\n")
	default:
		fmt.Fprint(w, "Give each repository its credentials:\n\n")
	}

	for _, cmd := range cmds {
		fmt.Fprintf(w, "  %s\n", p.Notice(cmd.String(keyFile)))
	}

	fmt.Fprintln(w)
}

func runGH(ctx context.Context, env *Env, cmd ghCommand, keyFile string) error {
	run := exec.CommandContext(ctx, cmd.args[0], cmd.args[1:]...)
	run.Stdout, run.Stderr = env.Stdout, env.Stderr

	if cmd.stdinKey {
		f, err := os.Open(keyFile)
		if err != nil {
			return err
		}
		defer f.Close()

		run.Stdin = f
	}

	if err := run.Run(); err != nil {
		return fmt.Errorf("%s: %w", cmd.String(keyFile), err)
	}

	return nil
}

func openBrowser(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}

	cmd := exec.Command(opener, url)
	if err := cmd.Start(); err != nil {
		return err
	}

	go func() { _ = cmd.Wait() }()

	return nil
}
