#!/usr/bin/env bash
# Package dependency notices, including the embedded kernel's source references.
set -euo pipefail
export GOWORK=off CGO_ENABLED=0
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . |
  sort -u | while read -r module dir; do
    [[ -n "$module" ]] || continue
    dest=".release-notices/$module"
    mkdir -p "$dest"
    cp -f "$dir"/LICENSE* "$dest/"
    if [[ -f "$dir/NOTICE" ]]; then
      cp -f "$dir/NOTICE" "$dest/"
    fi
    if [[ "$module" == github.com/goccy/go-linux ]]; then
      cp -Rf "$dir/THIRD-PARTY.md" "$dir/licenses" "$dest/"
      find "$dest/licenses" -type d -exec chmod u+w {} +
    fi
  done
