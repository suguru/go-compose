package compose

import (
	"fmt"
	"strconv"

	"go.yaml.in/yaml/v3"
)

type Ulimit struct {
	Name       string
	Soft, Hard int64
}

func (l Ulimit) String() string { return fmt.Sprintf("%s=%d:%d", l.Name, l.Soft, l.Hard) }

func limitValue(n *yaml.Node, loc string) (int64, error) {
	v, err := strconv.ParseInt(n.Value, 10, 64)
	if n.Kind != yaml.ScalarNode || (n.Tag != "!!int" && n.Tag != "!!str") || err != nil || v < -1 {
		return 0, fmt.Errorf("%s: expected a non-negative integer or -1 for unlimited", loc)
	}
	return v, nil
}

func parseUlimits(n *yaml.Node, loc string) ([]Ulimit, error) {
	var limits []Ulimit
	err := mapping(n, loc, func(name string, item *yaml.Node) error {
		field := loc + "." + name
		switch name {
		case "as", "core", "cpu", "data", "fsize", "locks", "memlock", "msgqueue", "nice", "nofile", "nproc", "rss", "rtprio", "rttime", "sigpending", "stack":
		default:
			return fmt.Errorf("%s: unsupported", field)
		}
		l := Ulimit{Name: name}
		if item.Kind == yaml.MappingNode {
			var soft, hard bool
			err := mapping(item, field, func(k string, value *yaml.Node) error {
				var err error
				switch k {
				case "soft":
					soft = true
					l.Soft, err = limitValue(value, field+".soft")
				case "hard":
					hard = true
					l.Hard, err = limitValue(value, field+".hard")
				default:
					return fmt.Errorf("%s.%s: unsupported", field, k)
				}
				return err
			})
			if err != nil {
				return err
			}
			if !soft || !hard {
				return fmt.Errorf("%s: both soft and hard are required", field)
			}
			if l.Hard != -1 && (l.Soft == -1 || l.Soft > l.Hard) {
				return fmt.Errorf("%s.soft: exceeds hard limit", field)
			}
		} else {
			v, err := limitValue(item, field)
			if err != nil {
				return err
			}
			l.Soft, l.Hard = v, v
		}
		limits = append(limits, l)
		return nil
	})
	return limits, err
}
