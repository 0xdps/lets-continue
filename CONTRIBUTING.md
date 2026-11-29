# Contributing

Thanks for helping. LetsContinue syncs your Cursor and VS Code AI chats between your Macs, encrypted before they leave the computer. This repository is the code that runs on your computer: the `letscontinue` helper (`agent/`) and the editor extension (`extension/`). The website and the sync server are not part of it.

## Before you start

- For anything bigger than a small fix, open an issue first so we can agree on the approach.
- Security problems go through [SECURITY.md](SECURITY.md), never a public issue.
- Participation is covered by the [code of conduct](CODE_OF_CONDUCT.md).

## Setup

You need:

- Go (the version in [agent/go.mod](agent/go.mod); the pinned toolchain downloads itself)
- Node 24 and pnpm 10 (`corepack enable` picks the pnpm version from `package.json`)
- [just](https://github.com/casey/just) (optional, wraps the commands below)

```bash
pnpm install
just check        # go vet and gofmt, go test, pnpm typecheck and test
```

## Layout

| Path | What |
|---|---|
| `agent/` | Go: the `letscontinue` helper. Packages live under `internal/` |
| `extension/` | The editor extension (TypeScript) |
| `scripts/` | Release checks and signing |
| `docs/` | [Releasing](docs/RELEASING.md) and [compatibility between versions](docs/COMPATIBILITY.md) |
| `verify.sh`, `VERIFY.md` | Check that your installed helper was built from this source |

`just --list` shows the recipes: run the agent from source (`just agent status`), run the extension in a development window (`just extension`), package it (`just package-extension`).

## Working safely on your own machine

`letscontinue install` edits real files in your home directory (editor hook files, a LaunchAgent). To try the installer or the agent without touching them, point both homes at a scratch directory:

```bash
export HOME="$(mktemp -d)" LC_HOME="$(mktemp -d)"
just agent install --no-agent
```

Never commit real chat content, tokens or keys, including in test fixtures. Build fixtures from synthetic text.

## Changes

- Keep changes focused, and add or update tests for behaviour you change.
- Run `just check` before opening a pull request.
- Code that reads or writes an editor's chat store must back up first, write atomically and refuse format versions it has not been tested against.
- Anything synced between a person's computers is versioned: a change that an older version would misread needs a format bump (see [COMPATIBILITY.md](docs/COMPATIBILITY.md)).
- Add an entry to `agent/CHANGELOG.md` or `extension/CHANGELOG.md` when users would notice the change. Write it for people using LetsContinue, not for developers.

## License

The source is under the [Functional Source License, Version 1.1, ALv2 Future License](LICENSE). By contributing, you agree that your contribution is licensed under it.
