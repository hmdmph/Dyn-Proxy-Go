#!/usr/bin/env bash
# Updates Go to the installed version and all modules to their latest ones.
# If anything changed, also bumps the patch version and adds a CHANGELOG.md
# section, then prints the new version. Prints nothing if all is up to date.
set -euo pipefail
cd "$(dirname "$0")/.."

modules() { go list -m -f '{{if not .Main}}{{.Path}} {{.Version}}{{end}}' all | sed '/^$/d' | sort; }

old_go=$(sed -n 's/^toolchain go//p' go.mod)
new_go=$(go env GOVERSION)
new_go=${new_go#go}
old_modules=$(modules)

go get -u -t ./... >&2
go mod edit -toolchain="go$new_go"
go mod tidy >&2
NEW_GO=$new_go perl -pi -e 's/golang:[0-9.]+-alpine/golang:$ENV{NEW_GO}-alpine/' Dockerfile

if git diff --quiet -- go.mod go.sum Dockerfile; then
  exit 0
fi

changes=
if [ "$old_go" != "$new_go" ]; then
  changes="- Go $new_go (was ${old_go:-not pinned})"$'\n'
fi
while read -r path version; do
  [ -z "$path" ] || changes+="- \`$path\` $version"$'\n'
done < <(comm -13 <(echo "$old_modules") <(modules))
[ -n "$changes" ] || changes="- Dependency metadata"$'\n'

old_version=$(sed -n 's/^VERSION=//p' Makefile)
version=${old_version%.*}.$(( ${old_version##*.} + 1 ))
export old_version version changes
perl -pi -e 's/^VERSION=.*/VERSION=$ENV{version}/' Makefile
perl -pi -e 's/(dyn-proxy-go:)\Q$ENV{old_version}\E$/$1$ENV{version}/' k8s/deployment.yaml
perl -0pi -e 's/^# Changelog\n/# Changelog\n\n## $ENV{version}\n\nAutomatic update of Go and dependencies:\n\n$ENV{changes}/' CHANGELOG.md
echo "$version"
