#!/bin/sh
set -eu

# Check the actual cross-compiled binary before GoReleaser can archive it.
metadata=$(go version -m "$1")
if ! printf '%s\n' "$metadata" | awk -v rev="$2" '
    $1 == "build" && $2 == "vcs=git" { git++ }
    $1 == "build" && $2 == "vcs.revision=" rev { revision++ }
    $1 == "build" && $2 == "vcs.modified=false" { clean++ }
    END { exit !(git == 1 && revision == 1 && clean == 1) }
'; then
    echo "Expected a clean Git build of $2 in $1" >&2
    exit 1
fi
