#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
read -r -a flags <<< "${GO_TEST_FLAGS:--race}"
package_list=$(go list ./...)
packages=()
while IFS= read -r package; do
  case "$package" in
    */e2e) ;;
    *) packages+=("$package") ;;
  esac
done <<< "$package_list"
go test "${flags[@]}" -mod=readonly -coverprofile=coverage.out "${packages[@]}"
