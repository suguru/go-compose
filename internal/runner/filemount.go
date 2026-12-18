package runner

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

// go-linux exports directories over 9p. Pin the selected host file and
// export only that inode, even if its original path is later replaced.
type fileShare struct {
	file *os.File
}

type fileView struct {
	*io.SectionReader
	info fs.FileInfo
}

func (v fileView) Stat() (fs.FileInfo, error) { return v.info, nil }
func (v fileView) Close() error               { return nil }

type shareRoot struct{ fs.FileInfo }

func (shareRoot) Name() string      { return "." }
func (shareRoot) IsDir() bool       { return true }
func (shareRoot) Mode() fs.FileMode { return fs.ModeDir | 0555 }
func (shareRoot) Size() int64       { return 0 }
func (shareRoot) Sys() any          { return nil }

func (s fileShare) Open(name string) (fs.File, error) {
	info, err := s.file.Stat()
	if err != nil {
		return nil, err
	}
	switch name {
	case ".":
		info = shareRoot{info}
	case "file":
		info = shareEntry{info}
	default:
		return nil, fs.ErrNotExist
	}
	return fileView{io.NewSectionReader(s.file, 0, info.Size()), info}, nil
}

type shareEntry struct{ fs.FileInfo }

func (shareEntry) Name() string { return "file" }

func (s fileShare) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." {
		return nil, fs.ErrInvalid
	}
	info, err := s.file.Stat()
	if err != nil {
		return nil, err
	}
	return []fs.DirEntry{fs.FileInfoToDirEntry(shareEntry{info})}, nil
}

// go-linux calls WriteFile with the entire updated contents.
func (s fileShare) WriteFile(name string, data []byte, _ fs.FileMode) error {
	if name != "file" {
		return fs.ErrPermission
	}
	if _, err := s.file.WriteAt(data, 0); err != nil {
		return err
	}
	return s.file.Truncate(int64(len(data)))
}

type fileMount struct {
	index          int
	source, target string
}

func openFileMount(v compose.Volume, info fs.FileInfo) (*volumeMount, error) {
	flags := os.O_RDONLY
	if !v.ReadOnly {
		flags = os.O_RDWR
	}
	f, err := os.OpenFile(v.HostPath, flags, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, fmt.Errorf("file changed while opening %s", v.HostPath)
	}
	return &volumeMount{
		Mount:  linux.Mount{Path: "/.go-compose-" + rand.Text(), FS: fileShare{f}, ReadOnly: v.ReadOnly},
		Closer: f,
		isFile: true,
	}, nil
}

// The base guest includes static BusyBox even when the service image has
// no shell or mount utilities. Read it once per stack on first use.
func mountTools(ctx context.Context) ([]byte, error) {
	base, err := linux.New(linux.Config{Limits: linux.Limits{MemoryBytes: 128 << 20}})
	if err != nil {
		return nil, err
	}
	data, err := base.Command("cat", "/bin/busybox").Output(ctx)
	return data, errors.Join(err, base.Close())
}

func setupMounts(ctx context.Context, vm *linux.Machine, s compose.Service, files []fileMount, data []byte) (err error) {
	guest, err := vm.FS(ctx)
	if err != nil {
		return fmt.Errorf("services.%s: mount setup: %w", s.Name, err)
	}
	defer func() { err = errors.Join(err, guest.Close()) }()
	dir := ".go-compose-tools-" + rand.Text()
	if err := guest.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, guest.Remove(dir)) }()
	name := dir + "/busybox"
	if err := guest.WriteFile(name, data, 0700); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, guest.Remove(name)) }()

	for _, file := range files {
		if err := file.bind(ctx, vm, "/"+name); err != nil {
			return fmt.Errorf("services.%s.volumes[%d]: %w", s.Name, file.index, err)
		}
	}
	if s.ShmSize > 0 {
		if err := mountShm(ctx, vm, "/"+name, s.ShmSize); err != nil {
			return fmt.Errorf("services.%s.shm_size: %w", s.Name, err)
		}
	}
	return nil
}

func (m fileMount) bind(ctx context.Context, vm *linux.Machine, tool string) error {
	// Do not truncate an existing target or interpolate paths into shell code.
	cmd := vm.Command(tool, "sh", "-ec", `
"$0" mkdir -p "$1"
if [ ! -e "$2" ]; then : >> "$2"; fi
test -f "$2" || { echo "target is not a regular file" >&2; exit 1; }
exec "$0" mount -o bind "$3" "$2"
`, tool, path.Dir(m.target), m.target, m.source)
	cmd.User, cmd.Dir = "0:0", "/"
	if out, err := cmd.CombinedOutput(ctx); err != nil {
		return fmt.Errorf("bind file at %s: %w %s", m.target, err, strings.TrimSpace(string(out)))
	}
	return nil
}
