#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

if [[ "${1:-}" == "--prefix" ]]; then
  if [[ $# -lt 2 ]]; then
    echo "usage: $0 [--prefix DIR]" >&2
    exit 1
  fi
  prefix="$2"
else
  if [[ "$(uname -s)" == "Darwin" ]]; then
    prefix="${HOME}/bin"
  else
    prefix="${HOME}/.local/bin"
  fi
fi

mkdir -p "${prefix}"

cd "${repo_root}"
go build -o "${prefix}/csweet" .

printf 'installed csweet to %s\n' "${prefix}/csweet"

case ":${PATH}:" in
  *":${prefix}:"*) ;;
  *)
    printf 'add %s to PATH to run csweet from anywhere\n' "${prefix}"
    ;;
esac
