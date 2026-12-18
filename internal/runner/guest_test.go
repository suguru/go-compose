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

func TestMySQLLogDirSetup(t *testing.T) {
	for _, tc := range []struct {
		name, user, mount string
		want              bool
	}{
		{"guest logs", "", "", true},
		{"mounted config", "", "/etc/mysql/conf.d/my.cnf", true},
		{"mounted log file", "", "/var/log/mysql/slow.log", true},
		{"mounted directory", "", "/var/log/mysql", false},
		{"mounted parent", "", "/var/log", false},
		{"mounted ancestor", "", "/var", false},
		{"explicit user", "1000:mysql", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := compose.Service{Image: "mysql:8.0.43", User: tc.user, Volumes: []compose.Volume{{Target: "/var/lib/mysql", Anonymous: true}}}
			if tc.mount != "" {
				s.Volumes = append(s.Volumes, compose.Volume{Target: tc.mount})
			}
			proc, _ := guestConfig(s, []string{"docker-entrypoint.sh", "mysqld"})
			if got := needsMySQLLogDir(s, proc); got != tc.want {
				t.Fatalf("prepare log directory = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestPostgresVolumeOwner(t *testing.T) {
	const data = "/var/lib/postgresql/data"
	const pin = "@sha256:b513c48566e4777cd3370451400000c78eda6a08131d68f4c31d4a76f27bd8fd"
	const vector = "pgvector/pgvector" + pin
	imageEnv := []string{"PGDATA=" + data}
	for _, tc := range []struct {
		name, image, user, dir, arg string
		volumes                     []compose.Volume
		want                        bool
	}{
		{"pgvector bind directory", vector, "", "", "postgres", []compose.Volume{{Target: data, HostPath: "/example/db"}}, true},
		{"pgvector tagged digest", "pgvector/pgvector:pg17" + pin, "", "", "-c", []compose.Volume{{Target: data, Named: true}}, true},
		{"pgvector read only", vector, "", "", "postgres", []compose.Volume{{Target: data, ReadOnly: true}}, false},
		{"default", "postgres:17-alpine", "", "", "postgres", []compose.Volume{{Target: data, Named: true}}, true},
		{"nested", "public.ecr.aws/docker/library/postgres:17", "", data + "/pgdata", "-c", []compose.Volume{{Target: data, Anonymous: true}}, true},
		{"custom path", "postgres", "", "/db/main", "postgres", []compose.Volume{{Target: "/db"}}, true},
		{"different directory", "postgres", "", data + "2", "postgres", []compose.Volume{{Target: data}}, false},
		{"read only child", "postgres", "", "", "postgres", []compose.Volume{{Target: data, ReadOnly: true}, {Target: "/var/lib/postgresql"}}, false},
		{"explicit user", "postgres", "123:456", "", "postgres", []compose.Volume{{Target: data}}, false},
		{"mounted accounts", "postgres", "", "", "postgres", []compose.Volume{{Target: data}, {Target: "/etc/passwd"}}, false},
		{"mounted etc", "postgres", "", "", "postgres", []compose.Volume{{Target: "/etc"}, {Target: data}}, false},
		{"client", "postgres", "", "", "psql", []compose.Volume{{Target: data}}, false},
		{"other image", "company/postgres", "", "", "postgres", []compose.Volume{{Target: data}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := compose.Service{Image: tc.image, User: tc.user, Volumes: tc.volumes}
			if tc.dir != "" {
				s.Env = []string{"PGDATA=" + tc.dir}
			}
			if got := needsPostgresUID(s, []string{"docker-entrypoint.sh", tc.arg}, imageEnv); got != tc.want {
				t.Fatalf("adjust postgres UID = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestPostgresPasswd(t *testing.T) {
	const root = "root:x:0:0:root:/root:/bin/sh\n"
	const pg = "postgres:x:70:70:PostgreSQL:/var/lib/postgresql:/bin/sh\n"
	const want = root + "postgres:x:1000:70:PostgreSQL:/var/lib/postgresql:/bin/sh\n"
	for _, data := range []string{root + pg, want} {
		if got, err := mountPasswd(data, "postgres"); err != nil || got != want {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	for _, data := range []string{root, root + pg + "app:x:1000:1000::/home/app:/bin/sh\n"} {
		if _, err := mountPasswd(data, "postgres"); err == nil {
			t.Fatal("accepted missing postgres or conflicting UID")
		}
	}
}
