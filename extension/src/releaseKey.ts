// The public key that signs LetsContinue helper releases (lc-release.json). The extension installs
// and updates the helper only from a release signed with it. Written by scripts/new-signing-key.mjs;
// the private half is the AGENT_SIGNING_KEY secret of the release workflow. Empty until then, and
// the extension then refuses to install a helper.
export const HELPER_RELEASE_KEY = ``;
