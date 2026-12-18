package runner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	linux "github.com/goccy/go-linux"
	"github.com/suguru/go-compose/internal/compose"
)

func writableDirectories(volumes []compose.Volume, mounts []linux.Mount) []string {
	var dirs []string
	for i, v := range volumes {
		// File shares have private staging paths. Check the final target.
		if v.Target == "/etc" || v.Target == "/etc/passwd" {
			return nil
		}
		if _, ok := mounts[i].FS.(*linux.HostDir); ok && !v.ReadOnly {
			dirs = append(dirs, strings.TrimPrefix(v.Target, "/"))
		}
	}
	return dirs
}

// go-linux gives every mount UID 1000 and ignores chown. Preserve the
// entrypoint's privilege drop by matching its account in the disposable guest.
func prepareVolumeOwner(ctx context.Context, vm *linux.Machine, image linux.OCIImage, dirs []string, postgres bool) (err error) {
	if len(dirs) == 0 {
		return nil
	}
	var uid uint32
	if !postgres {
		uid, err = imageVolumeUID(ctx, image, dirs)
		if err != nil || uid == 0 {
			return err
		}
	}
	guest, err := vm.FS(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, guest.Close()) }()
	const file = "etc/passwd"
	// Never follow guest links into a host share.
	dir, err := guest.Lstat("etc")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !dir.IsDir() {
		return err
	}
	info, err := guest.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return err
	}
	data, err := guest.ReadFile(file)
	if err != nil {
		return err
	}
	// PGDATA can be absent from the image, so use its known account.
	account := "postgres"
	if !postgres {
		account = volumeAccount(string(data), uid)
		if account == "" {
			return nil
		}
	}
	updated, err := mountPasswd(string(data), account)
	if err != nil {
		return err
	}
	return guest.WriteFile(file, []byte(updated), 0644)
}

// Inspect the original directories before they are hidden by host mounts.
// This machine has no host shares, networking or application process.
func imageVolumeUID(ctx context.Context, image linux.OCIImage, dirs []string) (uid uint32, err error) {
	vm, err := linux.New(linux.Config{Image: image, Limits: linux.Limits{MemoryBytes: 128 << 20}})
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, vm.Close()) }()
	guest, err := vm.FS(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, guest.Close()) }()
	for _, dir := range dirs {
		info, err := guest.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if !info.IsDir() {
			continue
		}
		id := info.Sys().(*linux.FileStat).Uid
		if id == 0 {
			continue
		}
		if id == 1000 || id == 65534 || (uid != 0 && uid != id) {
			return 0, nil
		}
		uid = id
	}
	return uid, nil
}

func volumeAccount(data string, uid uint32) string {
	want := strconv.FormatUint(uint64(uid), 10)
	var account string
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) != 7 {
			continue
		}
		if fields[2] == "1000" {
			return ""
		}
		if fields[2] == want {
			if account != "" {
				return ""
			}
			account = fields[0]
		}
	}
	return account
}

func mountPasswd(data, account string) (string, error) {
	lines := strings.Split(data, "\n")
	found := false
	for i, line := range lines {
		fields := strings.Split(line, ":")
		if len(fields) != 7 {
			continue
		}
		if fields[0] == account {
			if fields[2] == "0" || found {
				return "", fmt.Errorf("cannot remap guest account %s", account)
			}
			fields[2] = "1000"
			lines[i] = strings.Join(fields, ":")
			found = true
		} else if fields[2] == "1000" {
			return "", fmt.Errorf("guest UID 1000 already belongs to %s", fields[0])
		}
	}
	if !found {
		return "", fmt.Errorf("guest %s account missing", account)
	}
	return strings.Join(lines, "\n"), nil
}
