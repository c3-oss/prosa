#!/bin/sh
# fetch-cli.sh — download the CLI archives of a published release and unpack them
# into dist/, where publish-npm.sh looks for them.

set -eu

: "${GITHUB_REF_NAME:?expected the tag, e.g. v1.0.0}"
version=${GITHUB_REF_NAME#v}

rm -rf dist
mkdir dist
gh release download "$GITHUB_REF_NAME" --dir dist --pattern 'prosa_*.tar.gz'
for archive in dist/prosa_*.tar.gz; do
    name=$(basename "$archive" .tar.gz)
    dir=dist/prosa_${name#"prosa_${version}_"}
    mkdir "$dir"
    tar -xzf "$archive" -C "$dir" prosa
done
