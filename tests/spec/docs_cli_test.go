package spec_test

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/cli"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// cliCommand is a command of the CLI's definition, by its path below
// checkmuxer, as in "github app key list".
type cliCommand struct {
	path  string
	leaf  bool
	flags []cliFlag
}

// cliFlag is a flag by the forms it is given in, as in "--name" and "-n".
type cliFlag struct {
	forms []string
	envs  []string
}

func cliCommands(t *testing.T) []cliCommand {
	t.Helper()

	model, err := cli.Model()
	if err != nil {
		t.Fatal(err)
	}

	var out []cliCommand

	var walk func(node *kong.Node, path []string)

	walk = func(node *kong.Node, path []string) {
		for _, child := range node.Children {
			if child.Type != kong.CommandNode || child.Hidden {
				continue
			}

			p := append(slices.Clone(path), child.Name)
			cmd := cliCommand{path: strings.Join(p, " "), leaf: !slices.ContainsFunc(child.Children, func(n *kong.Node) bool { return n.Type == kong.CommandNode })}

			for _, group := range child.AllFlags(true) {
				for _, f := range group {
					// kong's own --help, which docs/cli.md gives every command
					// in its opening paragraph.
					if f.Name == "help" {
						continue
					}

					if f.Tag.Negatable != "" {
						t.Fatalf("%s --%s: a negatable flag, which this test doesn't read", cmd.path, f.Name)
					}

					flag := cliFlag{forms: []string{"--" + f.Name}}
					if env := f.Tag.Get("cmenv"); env != "" {
						flag.envs = []string{env}
					}
					if f.Short != 0 {
						flag.forms = append(flag.forms, "-"+string(f.Short))
					}

					for _, a := range f.Aliases {
						flag.forms = append(flag.forms, "--"+a)
					}

					cmd.flags = append(cmd.flags, flag)
				}
			}

			out = append(out, cmd)
			walk(child, p)
		}
	}

	walk(model.Node, nil)

	return out
}

const cliDoc = "docs/cli.md"

// commandHeading is a heading that names a command, as in "github app key
// list", rather than a topic, as in "Fake flags".
var commandHeading = regexp.MustCompile(`^[a-z][a-z-]*(?: [a-z][a-z-]*)*$`)

// fakeFlagsRef, in a synopsis, stands for the flags of the "Fake flags"
// section.
const fakeFlagsRef = "FAKE FLAG"

var synopsisFlag = regexp.MustCompile(`(?:^|[\s\[(|])(--?[A-Za-z][\w-]*)`)

func section(t *testing.T, sections []spec.DocSection, level int, heading string) spec.DocSection {
	t.Helper()

	i := slices.IndexFunc(sections, func(s spec.DocSection) bool { return s.Level == level && s.Heading == heading })
	if i < 0 {
		t.Fatalf("no %s %s", strings.Repeat("#", level), heading)
	}

	return sections[i]
}

func TestDocsHaveASectionForEachCommand(t *testing.T) {
	t.Parallel()

	commands := map[string]bool{}
	for _, c := range cliCommands(t) {
		commands[c.path] = c.leaf
	}

	documented := map[string]bool{}

	for _, s := range spec.DocSections(t, cliDoc) {
		if s.Level != 2 || !commandHeading.MatchString(s.Heading) {
			continue
		}

		documented[s.Heading] = true

		if _, ok := commands[s.Heading]; !ok {
			t.Errorf("%s has a section for %q, which isn't a command", cliDoc, s.Heading)
		}
	}

	for _, path := range slices.Sorted(maps.Keys(commands)) {
		if commands[path] && !documented[path] {
			t.Errorf("%s has no section for the command %q", cliDoc, path)
		}
	}
}

func TestDocsListTheFlagsOfEachCommand(t *testing.T) {
	t.Parallel()

	sections := spec.DocSections(t, cliDoc)
	root := section(t, sections, 1, "Command line")
	fakeFlags := section(t, sections, 2, "Fake flags")
	commands := cliCommands(t)

	for _, cmd := range commands {
		if !cmd.leaf {
			continue
		}

		t.Run(cmd.path, func(t *testing.T) {
			t.Parallel()

			own := section(t, sections, 2, cmd.path)
			if own.Synopsis == "" {
				t.Fatalf("%s: ## %s has no synopsis", cliDoc, cmd.path)
			}

			// What only this command's flags may hold.
			scoped := []spec.DocSection{own}
			if strings.Contains(own.Synopsis, fakeFlagsRef) {
				scoped = append(scoped, fakeFlags)
			}

			// What may also describe other commands' flags: the opening
			// section, and those of the groups the command is in.
			shared := []spec.DocSection{root}

			for _, s := range sections {
				if s.Level == 2 && strings.HasPrefix(cmd.path, s.Heading+" ") {
					shared = append(shared, s)
				}
			}

			form := map[string]int{}

			for i, f := range cmd.flags {
				for _, fm := range f.forms {
					form[fm] = i
				}
			}

			t.Run("synopsis", func(t *testing.T) {
				t.Parallel()

				seen := map[int]bool{}

				for _, s := range append(scoped, root) {
					for _, m := range synopsisFlag.FindAllStringSubmatch(s.Synopsis, -1) {
						i, ok := form[m[1]]
						if !ok {
							t.Errorf("the synopsis in ## %s has %s, which %s doesn't take", s.Heading, m[1], cmd.path)
							continue
						}

						seen[i] = true
					}
				}

				for i, f := range cmd.flags {
					if !seen[i] {
						t.Errorf("no synopsis for %s has %s", cmd.path, strings.Join(f.forms, ", "))
					}
				}
			})

			t.Run("descriptions", func(t *testing.T) {
				t.Parallel()

				described := map[int]bool{}

				for _, s := range slices.Concat(scoped, shared) {
					for _, item := range s.Items {
						forms := itemFlags(item)
						if len(forms) == 0 {
							continue
						}

						flags := map[int]bool{}

						for _, fm := range forms {
							i, ok := form[fm]
							if !ok {
								if slices.ContainsFunc(scoped, func(o spec.DocSection) bool { return o.Heading == s.Heading }) {
									t.Errorf("## %s describes %s, which %s doesn't take", s.Heading, fm, cmd.path)
								}

								continue
							}

							flags[i] = true
						}

						for i := range flags {
							described[i] = true

							for _, fm := range cmd.flags[i].forms {
								if !slices.Contains(forms, fm) {
									t.Errorf("## %s describes %s without its form %s", s.Heading, strings.Join(forms, ", "), fm)
								}
							}
						}
					}
				}

				for i, f := range cmd.flags {
					if !described[i] {
						t.Errorf("%s doesn't describe %s's flag %s", cliDoc, cmd.path, strings.Join(f.forms, ", "))
					}
				}
			})
		})
	}

	t.Run("groups", func(t *testing.T) {
		t.Parallel()

		// A flag described for a group of commands, or for all of them, is
		// a flag of one of them at least.
		for _, s := range sections {
			if s.Level != 1 && (s.Level != 2 || !commandHeading.MatchString(s.Heading) || slices.ContainsFunc(commands, func(c cliCommand) bool { return c.leaf && c.path == s.Heading })) {
				continue
			}

			for _, item := range s.Items {
				for _, fm := range itemFlags(item) {
					if !slices.ContainsFunc(commands, func(c cliCommand) bool {
						return c.leaf && (s.Level == 1 || strings.HasPrefix(c.path, s.Heading+" ")) && slices.ContainsFunc(c.flags, func(f cliFlag) bool { return slices.Contains(f.forms, fm) })
					}) {
						t.Errorf("## %s describes %s, which none of its commands takes", s.Heading, fm)
					}
				}
			}
		}
	})
}

// itemFlags returns the flags an item describes, by the forms it gives, as
// in "--name" for "`--name NAME`".
func itemFlags(item spec.DocItem) []string {
	var out []string

	for _, term := range item.Terms {
		if word, _, _ := strings.Cut(term, " "); strings.HasPrefix(word, "-") {
			out = append(out, word)
		}
	}

	return out
}

// environmentDocs are the docs whose Environment section lists environment
// variables checkmuxer reads.
var environmentDocs = []string{cliDoc, "docs/reporting.md"}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func TestDocsListTheEnvironmentVariablesTheCLIReads(t *testing.T) {
	t.Parallel()

	reads := map[string]bool{}
	for _, name := range cli.Environment() {
		reads[name] = true
	}

	for _, c := range cliCommands(t) {
		for _, f := range c.flags {
			for _, e := range f.envs {
				reads[e] = true
			}
		}
	}

	documented := map[string]bool{}

	for _, doc := range environmentDocs {
		env := section(t, spec.DocSections(t, doc), 2, "Environment")

		var names []string

		for _, item := range env.Items {
			for _, term := range item.Terms {
				if !envName.MatchString(term) {
					t.Errorf("%s: ## Environment lists %q, which isn't an environment variable's name", doc, term)
					continue
				}

				names = append(names, term)
			}
		}

		if len(names) == 0 {
			t.Errorf("%s: ## Environment lists no variables", doc)
		}

		for _, n := range names {
			documented[n] = true

			if !reads[n] {
				t.Errorf("%s lists %s, which checkmuxer doesn't read", doc, n)
			}
		}
	}

	for _, n := range slices.Sorted(maps.Keys(reads)) {
		if !documented[n] {
			t.Errorf("checkmuxer reads %s, which %s don't list", n, fmt.Sprint(environmentDocs))
		}
	}
}
