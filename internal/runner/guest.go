package runner

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/distribution/reference"
	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func guestConfig(s compose.Service, args []string) (linux.ProcessConfig, linux.Limits) {
	proc := linux.ProcessConfig{Env: s.Env, WorkDir: s.Dir, User: s.User}
	var limits linux.Limits
	if !serverImage(s, args, "mysqld", "docker.io/library/mysql", "public.ecr.aws/docker/library/mysql") {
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

func serverImage(s compose.Service, args []string, server string, repos ...string) bool {
	if s.Build != nil || s.Entrypoint != nil || len(args) < 2 || path.Base(args[0]) != "docker-entrypoint.sh" {
		return false
	}
	if args[1] != server && !strings.HasPrefix(args[1], "-") {
		return false
	}
	ref, err := reference.ParseNormalizedNamed(s.Image)
	if err != nil {
		return false
	}
	return slices.Contains(repos, ref.Name())
}

// The volume-compatible MySQL user cannot create directories under /var/log.
// Only create a missing guest directory. Never change a mounted directory or
// its permissions, including when a parent of the log directory is shared.
func needsMySQLLogDir(s compose.Service, proc linux.ProcessConfig) bool {
	if s.User != "" || proc.User != "1000:mysql" {
		return false
	}
	for _, v := range s.Volumes {
		switch v.Target {
		case "/var", "/var/log", "/var/log/mysql":
			return false
		}
	}
	return true
}

func prepareMySQLLogDir(ctx context.Context, vm *linux.Machine) error {
	cmd := vm.Command("/bin/sh", "-ec", `
if [ ! -d /var/log/mysql ]; then
	mkdir -m 0750 /var/log/mysql
	chown 1000:mysql /var/log/mysql
fi`)
	cmd.User, cmd.Dir = "0:0", "/"
	if out, err := cmd.CombinedOutput(ctx); err != nil {
		return fmt.Errorf("prepare /var/log/mysql: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func needsPostgresUID(s compose.Service, args, imageEnv []string) bool {
	if s.User != "" || len(s.Volumes) == 0 || !serverImage(s, args, "postgres",
		"docker.io/library/postgres", "public.ecr.aws/docker/library/postgres", "docker.io/pgvector/pgvector") {
		return false
	}
	var data string
	for _, env := range [][]string{imageEnv, s.Env} {
		for _, entry := range env {
			if dir, ok := strings.CutPrefix(entry, "PGDATA="); ok {
				data = path.Clean(dir)
			}
		}
	}
	// A nested mount takes precedence over its parent. Never edit a
	// user-provided account database.
	var target string
	var writable bool
	for _, v := range s.Volumes {
		if v.Target == "/etc" || v.Target == "/etc/passwd" {
			return false
		}
		if len(v.Target) > len(target) && (data == v.Target || strings.HasPrefix(data, v.Target+"/")) {
			target, writable = v.Target, !v.ReadOnly
		}
	}
	return writable
}
