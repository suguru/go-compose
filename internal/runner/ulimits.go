package runner

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/suguru/go-compose/internal/compose"
)

func limitArg(v int64) string {
	if v == -1 {
		return "unlimited"
	}
	return strconv.FormatInt(v, 10)
}

// go-linux starts each command independently. Set limits in the guest,
// passing the original argv as positional parameters without shell evaluation.
func withUlimits(limits []compose.Ulimit, args []string) []string {
	if len(limits) == 0 {
		return args
	}
	var script strings.Builder
	script.WriteString("if command -v prlimit >/dev/null 2>&1; then exec prlimit")
	for _, l := range limits {
		fmt.Fprintf(&script, " --%s=%s:%s", l.Name, limitArg(l.Soft), limitArg(l.Hard))
	}
	script.WriteString(" -- \"$@\"; fi\n")
	// Minimal images such as BusyBox only provide the shell builtin.
	for _, l := range limits {
		flag := map[string]string{"nofile": "n", "nproc": "u", "cpu": "t", "core": "c", "fsize": "f", "memlock": "l", "stack": "s", "data": "d", "as": "v", "rss": "m"}[l.Name]
		soft, hard := l.Soft, l.Hard
		switch l.Name {
		case "memlock", "stack", "data", "as", "rss":
			// The shell takes KiB. Never round a byte limit.
			if soft > 0 && soft%1024 != 0 || hard > 0 && hard%1024 != 0 {
				flag = ""
			}
			if soft > 0 {
				soft /= 1024
			}
			if hard > 0 {
				hard /= 1024
			}
		case "core", "fsize":
			// Block sizes differ between shells.
			if soft > 0 || hard > 0 {
				flag = ""
			}
		}
		if flag == "" {
			fmt.Fprintf(&script, "echo 'ulimits.%s requires prlimit' >&2; exit 1\n", l.Name)
			break
		}
		// Set both together first so a new hard limit below the old soft
		// limit is valid, then lower the soft limit if necessary.
		fmt.Fprintf(&script, "ulimit -SH%s %s || exit 1\n", flag, limitArg(hard))
		if soft != hard {
			fmt.Fprintf(&script, "ulimit -S%s %s || exit 1\n", flag, limitArg(soft))
		}
	}
	script.WriteString(`exec "$@"`)
	return append([]string{"/bin/sh", "-c", script.String(), "go-compose"}, args...)
}
