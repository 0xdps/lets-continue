// The public key that signs LetsContinue helper releases (lc-release.json). The extension installs
// and updates the helper only from a release signed with it. Written by scripts/new-signing-key.mjs;
// the private half is the AGENT_SIGNING_KEY secret of the release workflow. If this is ever empty, the
// extension refuses to install a helper.
export const HELPER_RELEASE_KEY = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAusECBag5zAYU8874hShJtC4goIHjhJfCrKU9POZcJxA=
-----END PUBLIC KEY-----`;
