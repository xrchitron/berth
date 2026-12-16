package skills

import _ "embed"

// BerthSkillMD is the embedded open-source SKILL.md installed by `berth setup`.
//
//go:embed berth/SKILL.md
var BerthSkillMD []byte
