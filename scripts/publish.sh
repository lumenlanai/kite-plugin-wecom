#!/bin/sh
set -eu

: "${RELEASE_TAG:?RELEASE_TAG is required}"
dist=${1:-dist}

name=$(jq -er .name "$dist/release.json")
version=$(jq -er .version "$dist/release.json")
if [ "$RELEASE_TAG" != "v$version" ]; then
	printf 'Release tag does not match the manifest version.\n' >&2
	exit 1
fi
if [ ! -f "$dist/plugin.json" ]; then
	printf 'Missing release attachment %s\n' "$dist/plugin.json" >&2
	exit 1
fi

set -- "$dist/release.json" "$dist/plugin.json"
names=$(jq -er '.artifacts[].url | split("/") | last' "$dist/release.json")
while IFS= read -r filename; do
	file="$dist/$filename"
	if [ ! -f "$file" ]; then
		printf 'Missing release attachment %s\n' "$file" >&2
		exit 1
	fi
	set -- "$@" "$file"
done <<EOF
$names
EOF

if gh release view "$RELEASE_TAG" >/dev/null 2>&1; then
	printf 'Release %s already exists.\n' "$RELEASE_TAG" >&2
	exit 1
fi
gh release create "$RELEASE_TAG" "$@" --verify-tag --title "$RELEASE_TAG" --notes "Kite plugin $name $version."
