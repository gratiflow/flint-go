#!/bin/sh
set -eu

root="$(CDPATH='' cd -- "$(dirname "$0")/../../.." && pwd)"
fixture="$root/examples/starter/web/testdata/speech"
work="$(mktemp -d "${TMPDIR:-/tmp}/flint-speech-consumer.XXXXXXXX")"
trap 'rm -rf "$work"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
models="${FLINT_SPEECH_MODELS:-$root/../speech/demo/public/models}"
engine="@gratiflow/speech@0.2.0"
if [ -n "${FLINT_SPEECH_ARCHIVE:-}" ]; then
    cp "$FLINT_SPEECH_ARCHIVE" "$work/speech.tgz"
    engine="$work/speech.tgz"
fi
if [ -n "${FLINT_SPEECH_WAV:-}" ]; then
    cp "$FLINT_SPEECH_WAV" "$work/test.wav"
elif command -v say >/dev/null; then
    say -v Milena --file-format=WAVE --data-format=LEI16@16000 -o "$work/test.wav" \
        "Завтра утром позвонить Анне в десять часов и подтвердить время встречи."
else
    echo "Set FLINT_SPEECH_WAV to the synthetic 16 kHz mono Russian WAV from the Speech consumer test." >&2
    exit 1
fi
if [ "$(wc -c <"$work/test.wav")" -lt 64000 ] || [ ! -d "$models" ]; then
    echo "Expected a short synthetic Russian FLINT_SPEECH_WAV and a prepared FLINT_SPEECH_MODELS directory." >&2
    exit 1
fi
models="$(CDPATH='' cd -- "$models" && pwd)"

# Install the Go candidate in an isolated module cache, without workspaces or replace.
export GOWORK=off
toolchain="$(go env GOROOT)"
shared="$(go env GOMODCACHE)"
export PATH="$toolchain/bin:$PATH"
export GOPROXY="file://$work/proxy,file://$shared/cache/download,${GOPROXY:-https://proxy.golang.org}"
export GONOPROXY=none GONOSUMDB=github.com/gratiflow/flint-go
export GOMODCACHE="$work/mod"
export GOFLAGS="${GOFLAGS:-} -modcacherw -trimpath"
python3 - "$root" "$work" <<'PY'
import json
import sys
import zipfile
from pathlib import Path

root, work = map(Path, sys.argv[1:])
module, version = "github.com/gratiflow/flint-go", "v0.0.0-flint.speech"
release = work / "proxy" / module / "@v"
release.mkdir(parents=True)
(release / (version + ".info")).write_text(json.dumps({"Version": version, "Time": "2026-12-31T00:00:00Z"}))
(release / (version + ".mod")).write_bytes((root / "go.mod").read_bytes())
files = [root / "go.mod", root / "go.sum", *root.glob("*.go")]
for folder in ("access", "adminauth", "ai", "api", "apitokens", "appearance", "authmail", "crud",
               "dashboard", "datagrid", "ext", "form", "history", "inbox", "inspector", "internal",
               "mcp", "monitor", "operations", "otp", "profile", "realtime", "resource", "sociallogin",
               "tags", "telemetry", "workflows", "views", "ui/scaffold", "ui/src/native"):
    files.extend((root / folder).rglob("*"))
with zipfile.ZipFile(release / (version + ".zip"), "w", zipfile.ZIP_DEFLATED) as archive:
    for path in files:
        if path.is_file() and not path.name.endswith("_test.go"):
            archive.write(path, f"{module}@{version}/{path.relative_to(root)}")
go = next(line for line in (root / "go.mod").read_text().splitlines() if line.startswith("go "))
(work / "go.mod").write_text(f"module example.test/speech\n\n{go}\n\nrequire {module} {version}\n")
PY
cp "$root/go.sum" "$fixture/main.go" "$fixture/sw.js" "$work/"
(
    cd "$work"
    go build -mod=mod -buildvcs=false -o panel .
    test "$(go list -m github.com/gratiflow/flint-go)" = "github.com/gratiflow/flint-go v0.0.0-flint.speech"
)

(cd "$root/ui/speech" && npm pack --pack-destination "$work")
for client in react vue; do
    cp -R "$root/ui/scaffold/$client" "$work/$client"
    cp "$root/ui/sdk/flint-$client.tgz" "$work/"
    (
        cd "$work/$client"
        install_dependencies() {
            npm install --save-exact --ignore-scripts --no-audit --no-fund --prefer-offline "$@"
        }
        # The old SDK has the same panel contract but predates text tools.
        install_dependencies "@gratiflow/flint-$client@1.0.0-rc.1"
        npm run build -- --logLevel warn --outDir previous
        install_dependencies "$work/flint-$client.tgz"
        npm run build -- --logLevel warn --outDir unregistered
        cp "$fixture/Tool.$client.js" Tool.js
        cat >vite.config.ts <<EOF
import { flintBuild } from '@gratiflow/flint-$client/build'

export default flintBuild('$client', {
  extensions: [{ id: 'fixture.tool', slots: { 'flint.text-tool.dictation': import.meta.dirname + '/Tool.js' } }],
})
EOF
        npm run build -- --logLevel warn --outDir tool
        install_dependencies "$work"/gratiflow-flint-speech-*.tgz "$engine"
        node --input-type=module - "$root/ui/speech/package-lock.json" "$client" "$work"/gratiflow-flint-speech-*.tgz <<'JS'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, realpathSync } from 'node:fs'

const lock = path => JSON.parse(readFileSync(path)).packages
const installed = lock('package-lock.json')
const engine = 'node_modules/@gratiflow/speech'
const sdk = 'node_modules/@gratiflow/flint-' + process.argv[3]
const adapter = 'node_modules/@gratiflow/flint-speech'
const integrity = path => 'sha512-' + createHash('sha512').update(readFileSync(path)).digest('base64')
assert.equal(installed[engine].version, '0.2.0')
assert.equal(installed[engine].integrity, lock(process.argv[2])[engine].integrity)
assert.equal(installed[sdk].integrity, integrity('../flint-' + process.argv[3] + '.tgz'))
assert.equal(installed[adapter].integrity, integrity(process.argv[4]))
for (const key of [engine, sdk, adapter]) {
  assert.deepEqual(Object.keys(installed).filter(path => path.endsWith(key)), [key])
  assert.equal(realpathSync(key), process.cwd() + '/' + key)
}
JS
        ./node_modules/.bin/gratiflow-speech-prepare "$work/models" "$models"
        cat >vite.config.ts <<EOF
import { flintBuild } from '@gratiflow/flint-$client/build'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

export default flintBuild('$client', {
  extensions: [speechExtension(decodeURIComponent(new URL('./Dictation.ts', import.meta.url).pathname))],
}).then(withSpeech)
EOF
        cat >Dictation.ts <<EOF
import { createDictation } from '@gratiflow/flint-speech/$client'
import type { SpeechDriver } from '@gratiflow/speech'

declare global { interface Window { testDriver?: SpeechDriver } }
export default createDictation({
  baseURL: '/static/speech',
  cachePrefix: 'fixture-$client:',
  languages: ['en', 'ru'],
  loadDriver: window.testDriver && (async () => window.testDriver!),
})
EOF
        npm run typecheck
        npm run build -- --logLevel warn
        node "$fixture/verify.mjs" "$work" "$client"
    )
done
