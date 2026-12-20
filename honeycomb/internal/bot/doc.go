// Package bot implements the HoneyComb bot gateway: one adapter contract that
// both the Discord and the Telegram transport implement, the three domain
// channel mappings (work, life, study), the escalation approval card, the PR
// approval card and the red alert card, and the allowlist that decides who may
// press an approval button.
//
// The package also degrades declarative GenUI artifacts into native chat cards:
// TranslateGenUIArtifact turns one validated UINode tree into the platform
// neutral GenUICard, the two adapters render that card into a Discord embed with
// components and a Telegram inline keyboard, and every primitive a chat message
// cannot render becomes a readable summary with the HoneyComb Companion link
// that opens it. The buttons of a published card carry HMAC signed callbacks
// that expire, and GenUIRouter verifies a press, checks the allowlist, takes the
// actor from the platform identity the adapter authenticated and hands the
// resulting UIActionEvent to the GenUI action pipeline, which deduplicates it by
// request id.
//
// The package never dials a real Discord or Telegram server in tests: both
// adapters talk through a small transport interface that a test replaces, so
// the whole gateway runs offline.
package bot
