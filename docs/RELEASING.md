# Releasing

The agent (`agent`, the `letscontinue` helper) and the extension (`extension`) are released, versioned and installed **separately**:

| | Version lives in | Changelog | Tag | Reaches users through |
|---|---|---|---|---|
| Agent (helper) | `agent/VERSION` | `agent/CHANGELOG.md` | `va-X.Y.Z` | This repository's GitHub releases, signed |
| Extension | `extension/package.json` | `extension/CHANGELOG.md` | `vx-X.Y.Z` | VS Code Marketplace and Open VSX |

The extension doesn't contain the helper. Setting up downloads the newest helper from `github.com/0xdps/lets-continue/releases/latest/download/`, checks the signature of `lc-release.json` against the key in `extension/src/releaseKey.ts` and the helper's SHA-256 against that manifest, then runs it to install itself into `~/.lc/bin`. Afterwards the extension checks for a newer helper every 12 hours and asks once per version; **Update** installs it the same way.

So a helper fix ships without an extension release, and an extension release never touches the helper.

Releases are made from this repository by its workflows, started with `just release <agent|extension> <version>`.

## One-time setup

1. Create the signing key: `node scripts/new-signing-key.mjs ~/letscontinue-agent-signing-key.pem`. It writes the private key there (mode 600, never printed) and the public key into `extension/src/releaseKey.ts`. Commit that file.
2. `gh secret set AGENT_SIGNING_KEY < ~/letscontinue-agent-signing-key.pem`, then back the file up (a password manager) and remove it from disk.
3. **VS Code Marketplace (Trusted Publishing, no token).** Azure DevOps retired the global access tokens the Marketplace used on 1 December 2026. Instead: on `marketplace.visualstudio.com/manage`, open publisher **0xlabs-space** → **Trusted Publishing** → **Create**, with repository owner `0xdps`, repository `lets-continue`, workflow `release-extension.yml`, and environment `production` (the release job runs in that GitHub environment). Then set the repository variable `VS_MARKETPLACE_TRUSTED_PUBLISHING` to `true` (`gh variable set VS_MARKETPLACE_TRUSTED_PUBLISHING --body true`). Until it is set, releases skip the Marketplace.
4. **Open VSX (Trusted Publishing, no token).** On open-vsx.org, register a trusted publisher for the **0xlabs-space** namespace: repository `0xdps/lets-continue`, workflow `release-extension.yml`, environment `production`. Then `gh variable set OPEN_VSX_TRUSTED_PUBLISHING --body true`. Copy and paste the repository name: a mistyped name (say a letter O for the zero in `0xdps`) makes Open VSX treat the repository as private and leave the entry pending, and then nothing matches. A correct public repository is active at once and needs no registration code. Open VSX requires the very first publish of an extension to use a token, so publish the first version by hand (upload, or `npx ovsx publish` with a token on your own machine); releases after that need no token.

Releases use the workflow's own token for GitHub, so nothing else is needed.

A lost or leaked signing key means a new key, an extension release carrying it, and helpers signed with the new key from then on. Extensions with the old key can't install those, so they must update first.

## Compatibility

Read [COMPATIBILITY.md](COMPATIBILITY.md). In short:

- **Extension and helper:** `letscontinue api` reports `api` and `version`. The extension accepts `api == API_VERSION` and `version >= MIN_HELPER_VERSION` (both in `extension/src/compat.ts`); otherwise it asks to update whichever side is behind. A change to an `letscontinue api` shape that an older extension would misread bumps `apiVersion` in `apicmd.go` and `API_VERSION` together. When the extension starts relying on new helper behaviour, raise `MIN_HELPER_VERSION`.
- **Helper and helper** (your computers, through the cloud): a change older helpers would misread bumps `eventsFormat`, `metaFormat` or the envelope version; older helpers hold that data back and ask to be updated. Adding a field they can ignore needs no bump.
- **Helper and server:** the sync API only gains routes and fields under `/v1`. Deploy it before releasing a helper that needs the change.

The extension always installs the **newest** helper. So the newest helper must speak the `letscontinue api` of the extensions people have. If a helper bumps `apiVersion`, release the matching extension right after it: until then, new installs ask people to update the extension first. `scripts/check-release.sh` warns about this.

## Tags and versions

- **Tags:** `va-X.Y.Z` releases the helper (agent), `vx-X.Y.Z` releases the extension. Always three plain numbers: no `v1.2`, no suffixes such as `-rc.1`, no extra segments. The workflows only start for tags of exactly that shape, and `scripts/check-release.sh` rejects anything else.
- **Forward only:** a release must be newer than the latest tag of its kind, and a tag is never reused. The check refuses otherwise.
- **Numbers:** minor for new behaviour or features, patch for fixes. Versions below 1.0 are early access.
- There are no pre-releases: whatever is tagged is published, and a helper release becomes the one every extension installs. To rehearse one first, use a dry run.

## Dry run

To check a release without publishing it, open **Actions**, choose **Release agent** or **Release extension**, and **Run workflow** on the branch you want (it can be a branch that isn't merged yet). It does the same work as a real release for the version currently in `agent/VERSION` or `extension/package.json`: the release checks, tests, build, signing (or packaging), and release notes. It then stops. Nothing is tagged, released or sent to a marketplace.

The run's summary shows the release notes, and the helpers and checksums (or the VSIX) are attached to the run for a week. An agent dry run needs `AGENT_SIGNING_KEY`, so it also proves the key works. An extension dry run still needs a published helper that speaks its `letscontinue api` version, so before the very first release it fails at that step, as the real one would.

## Releasing the helper

1. Add a `## X.Y.Z` section to `agent/CHANGELOG.md`, written for people using LetsContinue, and set `agent/VERSION`. Merge to `trunk`.
2. `just release-check agent X.Y.Z` (it changes nothing), then `just release agent X.Y.Z`. That tags `va-X.Y.Z` on what is on GitHub and pushes the tag. It refuses with uncommitted changes.
3. `release-agent.yml` tests, builds `lc-darwin-arm64` and `lc-darwin-x64` reproducibly, writes and signs `lc-release.json`, and publishes the helpers, the manifest and checksums as this repository's latest release. It then checks that `releases/latest/download/lc-release.json` serves the new version. Within 12 hours every extension offers the update.

## Publishing an existing release to the marketplaces

If a marketplace step failed, or was switched off when the tag was pushed, run **Release extension** by hand with `publish_tag` set to the tag (for example `vx-0.0.3`): `gh workflow run "Release extension" -f publish_tag=vx-0.0.3`. It builds that tag, leaves the existing GitHub release alone and publishes to the marketplaces.

## Releasing the extension

1. Add a `## X.Y.Z` section to `extension/CHANGELOG.md` (the marketplace shows this file) and set `version` in `extension/package.json`. Merge to `trunk`.
2. `just release-check extension X.Y.Z`. It refuses unless a released helper speaks the extension's `API_VERSION`, is at least `MIN_HELPER_VERSION`, and the extension carries a release key. Then `just release extension X.Y.Z`.
3. `release-extension.yml` checks that the published latest helper speaks its `letscontinue api`, tests, packages one VSIX for every Mac, publishes it to a GitHub release (never the "latest", which is reserved for helpers), then to the marketplaces.

## Changelog style

Written for people using LetsContinue, not for developers: what they can do now or what stopped going wrong. Newest version first, one `## X.Y.Z` heading each, short bullets. `scripts/changelog-section.sh <file> <version>` prints one entry; a release fails if its entry is missing or empty.
