// Package skills embeds the Agent Skills shipped with Personal OS so that
// `pc skill install` works from the single binary.
package skills

import "embed"

// FS contains one directory per skill (SKILL.md plus optional references/).
//
//go:embed */SKILL.md */references/*.md
var FS embed.FS
