package cli_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/kong"

	"github.com/aucampia/checkmuxer/internal/cli"
)

// otherFlags are flags of other programs that checkmuxer's messages name.
var otherFlags = map[string]bool{}

var messageFlag = regexp.MustCompile(`(?:^|[\s(\x60/|])(--[a-z][a-z-]*)`)

// TestMessagesNameFlagsThatExist catches a message left naming a flag that
// was renamed or removed.
func TestMessagesNameFlagsThatExist(t *testing.T) {
	t.Parallel()

	model, err := cli.Model()
	if err != nil {
		t.Fatal(err)
	}

	flags := map[string]bool{"--help": true}

	var walk func(node *kong.Node)

	walk = func(node *kong.Node) {
		if node.Hidden {
			return
		}

		for _, f := range node.Flags {
			flags["--"+f.Name] = true
		}

		for _, child := range node.Children {
			walk(child)
		}
	}

	walk(model.Node)

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}

		fset := token.NewFileSet()

		parsed, err := parser.ParseFile(fset, file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		ast.Inspect(parsed, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}

			s, err := strconv.Unquote(lit.Value)
			// A bare word is an argument to a program, not a message.
			if err != nil || !strings.Contains(s, " ") {
				return true
			}

			for _, m := range messageFlag.FindAllStringSubmatch(s, -1) {
				if !flags[m[1]] && !otherFlags[m[1]] {
					t.Errorf("%s: a message names %s, which no command takes", fset.Position(lit.Pos()), m[1])
				}
			}

			return true
		})
	}
}
