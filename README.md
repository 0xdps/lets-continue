# LetsContinue: the code that runs on your computer

[LetsContinue](https://letscontinue.app) keeps your Cursor and VS Code AI chats in sync across your computers, end-to-end encrypted.

This repository is the source of everything LetsContinue runs on your computer: the part that reads your chats, decides what may leave the machine, encrypts it, and writes chats back into your editor. It is published so you don't have to take our word for any of that.

| Folder | What it is |
|---|---|
| [`agent/`](agent) | `lc`, the helper the extension ships and runs in the background (Go) |
| [`extension/`](extension) | The Cursor and VS Code extension (TypeScript) |

The sync server is not here. It is designed so it doesn't need to be trusted: it only ever receives data that is already encrypted, and it never has the key.

## Where to look

| Question | Where it's answered |
|---|---|
| How is my key made, and where is it kept? | [`agent/internal/crypt/crypt.go`](agent/internal/crypt/crypt.go), [`agent/internal/config/cloud.go`](agent/internal/config/cloud.go) |
| What exactly is uploaded, and is it encrypted first? | [`agent/internal/syncer/syncer.go`](agent/internal/syncer/syncer.go): every upload goes through `Key.Seal` |
| What is held back as a possible secret? | [`agent/internal/scan/scan.go`](agent/internal/scan/scan.go) |
| How do "keep on this computer only" and "don't save" work? | [`agent/internal/project/project.go`](agent/internal/project/project.go), [`agent/internal/capture/capture.go`](agent/internal/capture/capture.go) |
| What does it write into my editor, and can it overwrite a chat? | [`agent/internal/restore/`](agent/internal/restore) |
| What does the server get told? | [`agent/internal/cloud/cloud.go`](agent/internal/cloud/cloud.go): every request the helper can make |
| Does the extension send anything anywhere? | [`extension/src/`](extension/src): it only runs the helper; it makes no network requests of its own |

## Check that your extension was built from this code

The helper is built reproducibly: the same source and the same version give a byte-identical binary on any Mac. So you can rebuild it yourself and compare it with the one inside your installed extension. See [VERIFY.md](VERIFY.md), or in short:

```bash
git clone https://github.com/0xdps/lets-continue.git && cd lets-continue
./verify.sh
```

Each release here will be tagged with the same version as the extension it matches (`v0.2.0` is extension 0.2.0). Verification works from the first tagged release.

## Security

Found a problem? Please report it privately: see [SECURITY.md](SECURITY.md).

## License

[Functional Source License 1.1, Apache 2.0 future license](LICENSE) (`FSL-1.1-ALv2`). In short:

- You may read, build, run, modify and share it for any purpose, including at work, except offering a competing product or service.
- Each version becomes available under the Apache License 2.0 two years after it is published.
