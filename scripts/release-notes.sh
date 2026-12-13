#!/bin/sh

set -eu

if [ "$#" -ne 2 ]; then
	echo "Usage: release-notes.sh CHANGELOG PUBLIC_VERSION" >&2
	exit 2
fi

changelog=$1
version=$2

if ! printf '%s\n' "$version" | awk '
	/^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/ { valid = 1 }
	END { exit(valid ? 0 : 1) }
'; then
	echo "release notes: PUBLIC_VERSION must be a stable vMAJOR.MINOR.PATCH value" >&2
	exit 2
fi
if [ ! -f "$changelog" ]; then
	echo "release notes: $changelog is missing" >&2
	exit 1
fi

heading="## $version"
count=$(awk -v heading="$heading" '$0 == heading { count++ } END { print count + 0 }' "$changelog")
if [ "$count" -ne 1 ]; then
	echo "release notes: expected exactly one \"$heading\" heading, found $count" >&2
	exit 1
fi

# Print the section body without its leading and trailing blank lines.
notes=$(awk -v heading="$heading" '
	$0 == heading { found = 1; next }
	found && /^## / { exit }
	found && (started || NF) { started = 1; print }
' "$changelog")
if [ -z "$notes" ]; then
	echo "release notes: the $version section is empty" >&2
	exit 1
fi
printf '%s\n' "$notes"
