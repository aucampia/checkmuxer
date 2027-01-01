package cli

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/config"
)

// The struct tags checkmuxer reads beside kong's own.
const (
	// envTag names the variable an option falls back to. kong's env tag
	// isn't used: it reads the process's environment, and a set variable
	// would conflict with an option rather than give way to it.
	envTag = "cmenv"
	// exclusiveTag names a group of which only one option may be given.
	// kong's xor isn't used: it counts a variable's value and a false
	// boolean as given.
	exclusiveTag = "exclusive"
	// lenientTag marks a variable whose bad value is warned of and left
	// out, rather than a usage error.
	lenientTag = "lenient"
	// yieldsTag names a variable that, when set, stops this one's value
	// from being given to the option: it is only checked and kept.
	yieldsTag = "yields"
	// nonEmptyTag marks an option that is refused when given empty.
	nonEmptyTag = "nonempty"
	// untrimmedTag marks a variable whose value keeps the space around it.
	untrimmedTag = "untrimmed"
	// negatedTag marks a boolean option whose variable says the opposite.
	negatedTag = "negated"
)

// resolver gives each option not on the command line its variable's value.
type resolver struct {
	lookup func(string) (string, bool)
	// used is the variable each flag, by name, took its value from.
	used map[string]string
	// held is the value, by flag name, of each variable that yielded.
	held     map[string]string
	warnings []string
	err      error
}

// Validate implements kong.Resolver.
func (r *resolver) Validate(*kong.Application) error { return nil }

// Resolve implements kong.Resolver. A bad value is kept for check, so its
// message names the variable rather than the option.
//
//nolint:nilnil // kong takes nil, nil as no value, and fails the parse on a sentinel.
func (r *resolver) Resolve(kctx *kong.Context, _ *kong.Path, flag *kong.Flag) (any, error) {
	name := flag.Tag.Get(envTag)
	if name == "" || r.lookup == nil {
		return nil, nil
	}

	raw, _ := r.lookup(name)

	value := strings.TrimSpace(raw)
	if value == "" || optionOfGroupGiven(kctx, flag.Tag.Get(exclusiveTag)) {
		return nil, nil
	}

	if flag.Tag.Has(untrimmedTag) {
		value = raw
	}

	if err := decodes(flag, value); err != nil {
		err = fmt.Errorf("%s: %w", name, err)

		switch {
		case flag.Tag.Has(lenientTag):
			r.warnings = append(r.warnings, err.Error()+"; leaving it out")
		case r.err == nil:
			r.err = err
		}

		return nil, nil
	}

	if other := flag.Tag.Get(yieldsTag); other != "" {
		if v, _ := r.lookup(other); strings.TrimSpace(v) != "" {
			if r.held == nil {
				r.held = map[string]string{}
			}

			r.held[flag.Name] = value

			return nil, nil
		}
	}

	if r.used == nil {
		r.used = map[string]string{}
	}

	r.used[flag.Name] = name

	if flag.Tag.Has(negatedTag) {
		// decodes has taken it for a boolean.
		b, _ := config.ParseBool(value)

		return strconv.FormatBool(!b), nil
	}

	return value, nil
}

// decodes says why value can't be flag's, when it can't.
func decodes(flag *kong.Flag, value string) error {
	var choices []string
	if flag.Enum != "" {
		choices = slices.DeleteFunc(slices.Clone(flag.EnumSlice()), func(c string) bool { return c == "" })
	}

	if choices != nil && !slices.Contains(choices, value) {
		return fmt.Errorf("%q isn't one of %s", value, strings.Join(choices, ", "))
	}

	scan := kong.Scan().PushTyped(value, kong.FlagValueToken)

	return flag.Mapper.Decode(&kong.DecodeContext{Value: flag.Value, Scan: scan}, reflect.New(flag.Target.Type()).Elem())
}

// optionOfGroupGiven says whether the command line gives an option of the
// exclusive group, other than a false boolean, which counts as not given.
func optionOfGroupGiven(kctx *kong.Context, group string) bool {
	return group != "" && slices.ContainsFunc(kctx.Path, func(p *kong.Path) bool {
		return p.Flag != nil && !p.Resolved && p.Flag.Tag.Get(exclusiveTag) == group && kctx.FlagValue(p.Flag) != false
	})
}

// fromVariable says whether the flag named got its value from its variable.
func fromVariable(kctx *kong.Context, name string) bool {
	return slices.ContainsFunc(kctx.Path, func(p *kong.Path) bool {
		return p.Flag != nil && p.Resolved && p.Flag.Name == name
	})
}

// checkExclusive refuses two options, or two variables, of one exclusive
// group. A value that is empty, false or the default gives no opinion.
func (r *resolver) checkExclusive(kctx *kong.Context) error {
	given := map[string][]string{}

	for _, p := range kctx.Path {
		if p.Flag == nil {
			continue
		}

		group := p.Flag.Tag.Get(exclusiveTag)
		if group == "" {
			continue
		}

		v := reflect.ValueOf(kctx.FlagValue(p.Flag))
		if v.IsZero() || v.Kind() == reflect.String && v.String() == p.Flag.Default {
			continue
		}

		name := "--" + p.Flag.Name
		if p.Resolved {
			name = r.used[p.Flag.Name]
		}

		if !slices.Contains(given[group], name) {
			given[group] = append(given[group], name)
		}

		if len(given[group]) > 1 {
			return errors.New(strings.Join(given[group], " and ") + " can't be used together")
		}
	}

	return nil
}

// check is what is wrong with the variables and the options together, run
// once every value is in.
func (r *resolver) check(kctx *kong.Context) error {
	if r.err != nil {
		return r.err
	}

	for _, p := range kctx.Path {
		// An empty directory would leave its variable to say, silently.
		if p.Flag != nil && !p.Resolved && p.Flag.Tag.Has(nonEmptyTag) && kctx.FlagValue(p.Flag) == "" {
			return fmt.Errorf("--%s is empty", p.Flag.Name)
		}
	}

	return r.checkExclusive(kctx)
}

// helpValue is a flag's help, naming its variable as kong names those of
// its own env tag.
func helpValue(value *kong.Value) string {
	name := value.Tag.Get(envTag)
	if name == "" {
		return kong.DefaultHelpValueFormatter(value)
	}

	if help, ok := strings.CutSuffix(value.Help, "."); ok {
		return help + " ($" + name + ")."
	}

	return value.Help + " ($" + name + ")"
}
