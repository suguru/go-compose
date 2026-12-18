package runner

import (
	"testing"

	"github.com/suguru/go-compose/internal/compose"
)

func TestMySQLGuestConfig(t *testing.T) {
	const pinned = "public.ecr.aws/docker/library/mysql:8.0.43@sha256:3e646bcda0d9448ffa3d2024eef04e1bca95528ec19b9e8b76749da9d97d4a10"
	const ram = 1 << 30
	data := compose.Volume{Target: "/var/lib/mysql", Named: true}
	for _, tc := range []struct {
		name      string
		service   compose.Service
		arg, user string
		memory    uint64
	}{
		{"pinned mirror", compose.Service{Image: pinned, Volumes: []compose.Volume{data}}, "mysqld", "1000:mysql", ram},
		{"anonymous", compose.Service{Image: "mysql:8", Volumes: []compose.Volume{{Target: data.Target, Anonymous: true}}}, "--skip-log-bin", "1000:mysql", ram},
		{"bind", compose.Service{Image: "docker.io/library/mysql:8", Volumes: []compose.Volume{{Target: data.Target}}}, "mysqld", "1000:mysql", ram},
		{"explicit user", compose.Service{Image: pinned, User: "123:456", Volumes: []compose.Volume{data}}, "mysqld", "123:456", ram},
		{"config only", compose.Service{Image: pinned, Volumes: []compose.Volume{{Target: "/etc/mysql/conf.d/my.cnf"}}}, "mysqld", "", ram},
		{"read only", compose.Service{Image: pinned, Volumes: []compose.Volume{{Target: data.Target, ReadOnly: true}}}, "mysqld", "", ram},
		{"client", compose.Service{Image: pinned, Volumes: []compose.Volume{data}}, "mysql", "", 0},
		{"custom image", compose.Service{Image: "company/mysql:8", Volumes: []compose.Volume{data}}, "mysqld", "", 0},
		{"custom build", compose.Service{Image: pinned, Build: &compose.Build{}, Volumes: []compose.Volume{data}}, "mysqld", "", 0},
		{"custom entrypoint", compose.Service{Image: pinned, Entrypoint: []string{"docker-entrypoint.sh"}, Volumes: []compose.Volume{data}}, "mysqld", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, limits := guestConfig(tc.service, []string{"docker-entrypoint.sh", tc.arg})
			if proc.User != tc.user || limits.MemoryBytes != tc.memory {
				t.Fatalf("user %q, memory %d; want %q, %d", proc.User, limits.MemoryBytes, tc.user, tc.memory)
			}
		})
	}
}
