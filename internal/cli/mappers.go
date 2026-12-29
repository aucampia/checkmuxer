package cli

import (
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/config"
)

// boolMapper takes every boolean option and variable as config.ParseBool
// does, since kong's refuses on, off, t and f.
type boolMapper struct{}

// IsBool implements kong.BoolMapper, so the option takes no value of its own.
func (boolMapper) IsBool() bool { return true }

// Decode implements kong.Mapper: a value comes after = or from a variable.
func (boolMapper) Decode(ctx *kong.DecodeContext, target reflect.Value) error {
	if ctx.Scan.Peek().Type != kong.FlagValueToken {
		target.SetBool(true)
		return nil
	}

	value := fmt.Sprint(ctx.Scan.Pop().Value)

	b, ok := config.ParseBool(value)
	if !ok {
		return fmt.Errorf("%q isn't a boolean, as in 1, true, yes, on, t or 0, false, no, off, f", value)
	}

	target.SetBool(b)

	return nil
}

// pathMapper takes a relative path from the working directory, and leaves
// ~ to the shell, unlike kong's path type, which it replaces.
func pathMapper(ctx *kong.DecodeContext, target reflect.Value) error {
	var path string
	if err := ctx.Scan.PopValueInto("path", &path); err != nil {
		return err
	}

	if path != "" && path != "-" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}

		path = abs
	}

	target.SetString(path)

	return nil
}
