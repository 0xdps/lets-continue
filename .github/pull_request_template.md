## What and why

<!-- What does this change, and why is it needed? Link the issue. -->

## How it was checked

<!-- Tests added or run, and anything you tried by hand. `just check` should pass. -->

## Checklist

- [ ] Chat content, tokens and keys never appear in logs, fixtures or test output
- [ ] Changes to editor-store reading or writing keep a backup and refuse unknown format versions
- [ ] Anything synced between computers that older versions would misread bumps its format version ([docs/COMPATIBILITY.md](../docs/COMPATIBILITY.md))
- [ ] `CHANGELOG.md` of the agent or extension has an entry if users would notice
