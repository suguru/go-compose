package compose

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Healthcheck struct {
	Args                                          []string
	Interval, Timeout, StartPeriod, StartInterval time.Duration
	Retries                                       int
}

func parseHealth(n *yaml.Node, loc string) (*Healthcheck, error) {
	h := &Healthcheck{Interval: 30 * time.Second, Timeout: 30 * time.Second, Retries: 3}
	disabled, none := false, false
	err := mapping(n, loc, func(k string, item *yaml.Node) error {
		field := loc + "." + k
		switch k {
		case "disable":
			if item.Tag != "!!bool" {
				return fmt.Errorf("%s: expected boolean", field)
			}
			return item.Decode(&disabled)
		case "test":
			if item.Kind == yaml.ScalarNode {
				cmd, e := value(item, field)
				if e != nil {
					return e
				}
				h.Args = []string{"/bin/sh", "-c", cmd}
			} else {
				args, e := list(item, field)
				if e != nil {
					return e
				}
				switch {
				case len(args) == 1 && args[0] == "NONE":
					none = true
				case len(args) > 1 && args[0] == "CMD":
					h.Args = args[1:]
				case len(args) == 2 && args[0] == "CMD-SHELL":
					h.Args = []string{"/bin/sh", "-c", args[1]}
				default:
					return fmt.Errorf("%s: expected CMD, CMD-SHELL or NONE", field)
				}
			}
		case "retries":
			count, err := strconv.Atoi(item.Value)
			if err != nil || count < 1 {
				return fmt.Errorf("%s: expected positive integer", field)
			}
			h.Retries = count
		case "interval", "timeout", "start_period", "start_interval":
			duration, e := time.ParseDuration(item.Value)
			if e != nil || duration < 0 || (k != "start_period" && duration < time.Millisecond) {
				return fmt.Errorf("%s: invalid duration", field)
			}
			switch k {
			case "interval":
				h.Interval = duration
			case "timeout":
				h.Timeout = duration
			case "start_period":
				h.StartPeriod = duration
			case "start_interval":
				h.StartInterval = duration
			}
		default:
			return fmt.Errorf("%s: unsupported", field)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if disabled || none {
		return nil, nil
	}
	if len(h.Args) == 0 || h.Args[0] == "" {
		return nil, fmt.Errorf("%s.test: command required", loc)
	}
	return h, nil
}

func (s Service) RestartPolicy() string {
	if s.MaxRetries > 0 {
		return fmt.Sprintf("%s:%d", s.Restart, s.MaxRetries)
	}
	return s.Restart
}

func (s *Service) restart(n *yaml.Node, loc string) error {
	raw, err := value(n, loc)
	if err != nil {
		return err
	}
	policy, count, limited := strings.Cut(raw, ":")
	switch policy {
	case "no", "always", "unless-stopped", "on-failure":
	default:
		return fmt.Errorf("%s: invalid restart policy", loc)
	}
	if limited {
		limit, e := strconv.Atoi(count)
		if policy != "on-failure" || e != nil || limit < 0 {
			return fmt.Errorf("%s: expected on-failure:N", loc)
		}
		s.MaxRetries = limit
	}
	s.Restart = policy
	return nil
}

func (s *Service) dependencies(n *yaml.Node, loc string) error {
	if n.Kind != yaml.MappingNode {
		deps, err := list(n, loc)
		s.Depends = deps
		return err
	}
	s.Conditions = map[string]string{}
	return mapping(n, loc, func(name string, item *yaml.Node) error {
		s.Depends = append(s.Depends, name)
		return mapping(item, loc+"."+name, func(k string, v *yaml.Node) error {
			if k == "required" && v.Tag == "!!bool" && v.Value == "true" {
				return nil
			}
			if k != "condition" {
				return fmt.Errorf("%s.%s.%s: unsupported", loc, name, k)
			}
			switch v.Value {
			case "service_started", "service_healthy", "service_completed_successfully":
				s.Conditions[name] = v.Value
			default:
				return fmt.Errorf("%s.%s.condition: unsupported condition", loc, name)
			}
			return nil
		})
	})
}
