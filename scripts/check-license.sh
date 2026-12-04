#!/bin/sh
set -eu

test -s LICENSE
grep -q 'Apache License' LICENSE
grep -q 'Version 2.0' LICENSE

if grep -En 'NAME HERE|A brief description of your|serve called|rootCmd.Flags\(\).BoolP\("toggle"' main.go cmd/*.go; then
  echo 'Found scaffold placeholder text' >&2
  exit 1
fi

echo 'License and scaffold checks passed'
