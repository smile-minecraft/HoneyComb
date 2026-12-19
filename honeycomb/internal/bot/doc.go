// Package bot implements the HoneyComb bot gateway: one adapter contract that
// both the Discord and the Telegram transport implement, the three domain
// channel mappings (work, life, study), the escalation approval card, the PR
// approval card and the red alert card, and the allowlist that decides who may
// press an approval button.
//
// The package never dials a real Discord or Telegram server in tests: both
// adapters talk through a small transport interface that a test replaces, so
// the whole gateway runs offline.
package bot
