set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

default:
    @just --list

# ---- checks -------------------------------------------------------------------------------

test: test-agent test-js

test-agent:
    cd agent && go test ./...

test-js:
    pnpm test

typecheck:
    pnpm typecheck

lint:
    cd agent && go vet ./... && test -z "$(gofmt -l .)"

# Everything CI runs.
check: lint test typecheck

# ---- the agent (letscontinue) -----------------------------------------------------------------------

build-agent:
    cd agent && go build -o ../dist/letscontinue ./cmd/letscontinue

# Run the agent from source: just agent status
agent *args:
    cd agent && go run ./cmd/letscontinue {{args}}

# Uses ~/.lc-dev and a local sync server (LC_SERVER, default http://localhost:8787), so test links never touch ~/.lc. For your real chats: LC_HOME=~/.lc just lc sync
# Run the locally built helper. Example: just lc link
lc *args: build-agent
    LC_HOME="${LC_HOME:-$HOME/.lc-dev}" \
    LC_SERVER="${LC_SERVER:-http://localhost:8787}" \
    LC_WEB="${LC_WEB:-http://localhost:4321}" \
    ./dist/letscontinue {{args}}

# Install a local build of the helper into ~/.lc/bin, with its hooks and background helper.
install:
    cd agent && go run ./cmd/letscontinue install

# ---- the extension ------------------------------------------------------------------------

# Another editor: just extension "Visual Studio Code"
# Open an editor window running the extension from source, with a local helper in extension/bin.
extension app="Cursor": build-agent
    mkdir -p extension/bin && cp dist/letscontinue extension/bin/letscontinue
    pnpm --filter letscontinue build
    open -n -a "{{app}}" --args --extensionDevelopmentPath="$PWD/extension"

# The helper isn't inside: setting up downloads it from GitHub releases. For a local helper, run `just install`.
# Package the extension into dist/letscontinue-<version>.vsix.
package-extension:
    pnpm --filter letscontinue run package

# Install a packaged extension into an editor, for testing the real thing: just install-extension Cursor
install-extension app="Cursor": package-extension
    "/Applications/{{app}}.app/Contents/Resources/app/bin/{{ if app == "Cursor" { "cursor" } else { "code" } }}" --install-extension "dist/letscontinue-$(node -p "require('./extension/package.json').version").vsix"

# ---- committing and releasing -------------------------------------------------------------

# Commit everything in this repository: just commit "Fix X"
commit message:
    git add -A
    git commit -m "{{message}}"

push:
    git push origin HEAD

# What a release would need, without releasing. Example: just release-check agent 0.2.0
release-check component version:
    scripts/check-release.sh "$(just _tag {{component}} {{version}})"

# The tag of a release: agent 0.2.0 is va-0.2.0, extension 0.3.0 is vx-0.3.0.
_tag component version:
    #!/usr/bin/env bash
    case "{{component}}" in
      agent) echo "va-{{version}}" ;;
      extension) echo "vx-{{version}}" ;;
      *) echo "component must be agent or extension" >&2; exit 1 ;;
    esac

# The helper (agent) goes first: an extension release is refused until a compatible one exists.
# Tag a release and push the tag, which starts its workflow. Example: just release agent 0.2.0
release component version: (release-check component version)
    #!/usr/bin/env bash
    set -euo pipefail
    [ -z "$(git status --porcelain)" ] || { echo "commit your changes first" >&2; exit 1; }
    git fetch --quiet origin
    [ "$(git rev-parse HEAD)" = "$(git rev-parse '@{upstream}')" ] || { echo "push (or pull) first: the tag must be on what is on GitHub" >&2; exit 1; }
    tag="$(just _tag {{component}} {{version}})"
    git tag "$tag"
    git push origin "$tag"
    echo "pushed $tag: https://github.com/0xdps/lets-continue/actions"
