package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/suguru/go-compose/internal/compose"
	"github.com/suguru/go-compose/internal/monitor"
	"github.com/suguru/go-compose/internal/runner"
)

// Run executes the CLI and returns its process exit code.
func Run(args []string) int {
	flags := flag.NewFlagSet("go-compose", flag.ContinueOnError)
	var files []string
	flags.Func("f", "Compose file (repeatable, default search: compose.yaml, compose.yml, docker-compose.yaml, docker-compose.yml)", func(v string) error {
		files = append(files, v)
		return nil
	})
	var options compose.Options
	flags.Func("profile", "Enable a service profile (repeatable, * for all)", func(v string) error {
		if v == "" {
			return errors.New("expected profile name")
		}
		options.Profiles = append(options.Profiles, v)
		return nil
	})
	flags.Func("env-file", "Read project variables from a dotenv file (repeatable)", func(v string) error {
		options.EnvFiles = append(options.EnvFiles, v)
		return nil
	})
	policy := runner.PullMissing
	pullSet := false
	flags.Func("pull", "Image policy: missing (default), always, never", func(v string) error {
		policy = runner.PullPolicy(v)
		pullSet = true
		if !policy.Valid() {
			return fmt.Errorf("expected missing, always or never")
		}
		return nil
	})
	noCache := flags.Bool("no-cache", false, "rebuild local images without reusing previous builds")
	var privateHosts []string
	flags.Func("allow-private-host", "exact hostname image builds may reach at private addresses, such as behind a VPN (repeatable)", func(v string) error {
		if v == "" {
			return errors.New("expected hostname")
		}
		privateHosts = append(privateHosts, v)
		return nil
	})
	tui := flags.Bool("tui", true, "show live guest metrics and logs")
	noTUI := flags.Bool("no-tui", false, "stream prefixed console logs without the dashboard")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: go-compose [-f FILE ...] [--env-file FILE] [--profile NAME] config | build [--no-cache] [--pull POLICY] [--allow-private-host HOST] | up [--no-cache] [--no-tui] [--pull POLICY] [--allow-private-host HOST]")
		fmt.Fprintln(flags.Output(), "config validates the stack. build prepares local images. up starts the dashboard. Use up --no-tui for console logs.")
		flags.PrintDefaults()
	}
	var action string
	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if flags.NArg() == 0 {
			break
		}
		if action != "" || flags.Arg(0) == "" {
			flags.Usage()
			return 2
		}
		action = flags.Arg(0)
		args = flags.Args()[1:]
	}
	if action == "" {
		flags.SetOutput(os.Stdout)
		flags.Usage()
		return 0
	}
	var tuiSet, noTUISet bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "tui":
			tuiSet = true
		case "no-tui":
			noTUISet = true
		}
	})
	if tuiSet && noTUISet {
		fmt.Fprintln(os.Stderr, "use either --tui or --no-tui")
		return 2
	}
	validAction := action == "up" || action == "build" || action == "config"
	if !validAction || (action != "up" && (tuiSet || noTUISet)) || (action == "config" && (pullSet || *noCache || len(privateHosts) > 0)) {
		flags.Usage()
		return 2
	}
	specified := len(files) > 0
	if !specified {
		files = []string{""}
	}
	var documents [][]byte
	for _, file := range files {
		data, err := readComposeFile(file, specified)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		documents = append(documents, data)
	}
	plan, warnings, err := options.ParseFiles(documents, filepath.Dir(files[0]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	for _, s := range plan {
		if s.Build != nil {
			s.Build.NoCache = s.Build.NoCache || *noCache
			s.Build.AllowPrivateHosts = privateHosts
		}
	}
	if pullSet {
		for i := range plan {
			plan[i].PullPolicy = string(policy)
		}
	}
	if action == "config" {
		if plan[0].Project != "" {
			fmt.Println("name=" + plan[0].Project)
		}
		for _, s := range plan {
			source := "image=" + s.Image
			if s.Build != nil {
				source = "build=" + s.Build.Context
				if s.Build.Dockerfile != "" {
					source += " dockerfile=" + s.Build.Dockerfile
				}
				if s.Build.NoCache {
					source += " no_cache=true"
				}
				if s.Build.Network != "" {
					source += " network=" + s.Build.Network
				}
				if s.Build.Target != "" {
					source += " target=" + s.Build.Target
				}
				if s.Image != "" {
					source += " image=" + s.Image
				}
			}
			if s.ContainerName != "" {
				source += " container_name=" + s.ContainerName
			}
			if s.User != "" {
				source += " user=" + s.User
			}
			if s.ShmSize > 0 {
				source += fmt.Sprintf(" shm_size=%d", s.ShmSize)
			}
			if len(s.Ulimits) > 0 {
				source += fmt.Sprintf(" ulimits=%v", s.Ulimits)
			}
			if s.PullPolicy != "" {
				source += " pull_policy=" + s.PullPolicy
			}
			fmt.Printf("%s  %s  depends_on=%v  ports=%v  volumes=%v profiles=%v restart=%s healthcheck=%t\n", s.Name, source, s.Depends, s.Ports, s.Volumes, s.Profiles, s.RestartPolicy(), s.Health != nil)
		}
		return 0
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if action == "build" {
		err = policy.Build(ctx, plan, monitor.Plain{})
	} else if *tui && !*noTUI {
		err = monitor.Live(ctx, plan, policy.Run)
	} else {
		fmt.Fprintln(os.Stderr, "Loopback ports only. Unhandled exits stop the stack. Ctrl-C to stop.")
		err = policy.Run(ctx, plan, monitor.Plain{})
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return 130
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return exit.ExitCode()
		}
		return 1
	}
	return 0
}

func readComposeFile(file string, specified bool) ([]byte, error) {
	if specified {
		return os.ReadFile(file)
	}
	for _, name := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		data, err := os.ReadFile(name)
		if !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
	}
	return nil, errors.New("no Compose file found: tried compose.yaml, compose.yml, docker-compose.yaml, docker-compose.yml")
}
