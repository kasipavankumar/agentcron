// Package agentcron embeds assets shipped inside the agentcron binary.
package agentcron

import _ "embed"

// SkillMD is the agent skill installed by 'agentcron skill install'.
//
//go:embed skill/agentcron/SKILL.md
var SkillMD string
