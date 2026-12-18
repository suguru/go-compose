#!/usr/bin/env bash
# Package dependency notices, including the embedded kernel's source references.
set -euo pipefail
export GOWORK=off CGO_ENABLED=0
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . |
  sort -u | while read -r module dir; do
    [[ -n "$module" ]] || continue
    dest=".release-notices/$module"
    mkdir -p "$dest"
    if [[ "$module" == github.com/suguru/go-linux-buildkit && "$dir" == *@v0.1.0 ]] && ! compgen -G "$dir/LICENSE*" >/dev/null; then
      printf '%s\n' 'https://github.com/suguru/go-linux-buildkit/tree/v0.1.0' \
        'The v0.1.0 module includes no LICENSE file.' > "$dest/SOURCE"
    else
      cp -f "$dir"/LICENSE* "$dest/"
    fi
    if [[ -f "$dir/NOTICE" ]]; then
      cp -f "$dir/NOTICE" "$dest/"
    fi
    if [[ "$module" == github.com/goccy/go-linux ]]; then
      cp -Rf "$dir/THIRD-PARTY.md" "$dir/licenses" "$dest/"
      find "$dest/licenses" -type d -exec chmod u+w {} +
    fi
  done
