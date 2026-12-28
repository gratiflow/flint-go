#!/bin/sh
# Keep this browser fixture out of ordinary Go tests and require all eight
# combinations, even when a selector, build tag or environment flag changed.
set -eu
export FLINT_PLAYWRIGHT_PACKAGE="$PWD/examples/starter/web/node_modules/playwright/index.mjs"
suite=TestPublicationSettingsBrowser
output=$("${GO:-go}" test -mod=readonly -tags flintbrowser -count=1 -v -run "^$suite\$" ./api/settings) || {
    printf '%s\n' "$output"
    exit 1
}
printf '%s\n' "$output"
for client in react vue; do
    for auth in laravel independent; do
        for lang in en ru; do
            name="$suite/$client/$auth/$lang"
            if ! printf '%s\n' "$output" | grep -Eq "^[[:space:]]*--- PASS: $name "; then
                echo "Missing browser pass for $name" >&2
                exit 1
            fi
        done
    done
done
