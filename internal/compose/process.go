package compose

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/mattn/go-shellwords"
	"go.yaml.in/yaml/v3"
)

// nil inherits the image default. An explicit empty list clears it.
func command(n *yaml.Node, loc string) ([]string, error) {
	if n.Tag == "!!null" {
		return nil, nil
	}
	var args []string
	var err error
	if n.Kind == yaml.SequenceNode {
		args, err = list(n, loc)
	} else {
		raw, e := value(n, loc)
		if e != nil {
			return nil, e
		}
		// Never evaluate variables or backticks on the host.
		parser := shellwords.Parser{}
		args, err = parser.Parse(raw)
		if err != nil || parser.Position >= 0 {
			return nil, fmt.Errorf("%s: invalid command or unquoted shell operator, use an argument list or explicit shell", loc)
		}
	}
	if args == nil && err == nil {
		args = []string{}
	}
	return args, err
}

var accountName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*\$?$`)

func parseUser(n *yaml.Node, loc string) (string, error) {
	if n.Tag == "!!str" || n.Tag == "!!int" {
		parts := strings.Split(n.Value, ":")
		if len(parts) <= 2 {
			for _, v := range parts {
				if accountName.MatchString(v) {
					continue
				}
				id, err := strconv.ParseUint(v, 10, 32)
				if err != nil || id == 1<<32-1 {
					return "", fmt.Errorf("%s: invalid user or group", loc)
				}
			}
			return n.Value, nil
		}
	}
	return "", fmt.Errorf("%s: expected user[:group]", loc)
}
