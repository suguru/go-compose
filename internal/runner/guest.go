package runner

import (
	"path"
	"strings"

	"github.com/distribution/reference"
	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func guestConfig(s compose.Service, args []string) (linux.ProcessConfig, linux.Limits) {
	proc := linux.ProcessConfig{Env: s.Env, WorkDir: s.Dir, User: s.User}
	var limits linux.Limits
	if !officialMySQLServer(s, args) {
		return proc, limits
	}

	// The temporary server started during initialization exceeds the
	// default 256 MiB. go-linux commits guest RAM on demand.
	limits.MemoryBytes = 1 << 30
	for _, v := range s.Volumes {
		// go-linux reports UID 1000 even after the entrypoint chowns the
		// data directory. Keep the mysql group and private volume modes.
		if proc.User == "" && v.Target == "/var/lib/mysql" && !v.ReadOnly {
			proc.User = "1000:mysql"
		}
	}
	return proc, limits
}

func officialMySQLServer(s compose.Service, args []string) bool {
	if s.Build != nil || s.Entrypoint != nil || len(args) < 2 || path.Base(args[0]) != "docker-entrypoint.sh" {
		return false
	}
	if args[1] != "mysqld" && !strings.HasPrefix(args[1], "-") {
		return false
	}
	ref, err := reference.ParseNormalizedNamed(s.Image)
	if err != nil {
		return false
	}
	return ref.Name() == "docker.io/library/mysql" || ref.Name() == "public.ecr.aws/docker/library/mysql"
}
