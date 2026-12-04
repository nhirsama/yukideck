package ai_usage

import "strings"

// agentFormatAliases normalizes strictly format-equivalent spellings of the same
// agent surface (e.g. underscore vs hyphen, full product name vs canonical slug)
// WITHOUT merging distinct product surfaces (CLI vs Desktop vs IDE Extension).
var agentFormatAliases = map[string]string{
	"claude-code":               "claude",
	"open-code":                 "opencode",
	"pi-agent":                  "pi",
	"gemini-cli":                "gemini",
	"qwen-code":                 "qwen",
	"qwen-cli":                  "qwen",
	"roo-code":                  "roocode",
	"kilo-code":                 "kilocode",
	"kilo-cli":                  "kilo",
	"copilot-cli":               "copilot",
	"github-copilot-cli":        "copilot",
	"deepseek-harness":          "dsh",
	"cursor-ide":                "cursor",
	"kimi-cli":                  "kimi",
	"antigravity-ide-extension": "antigravity-extension",
	"mimo-code":                 "micode",
	"mimo-desktop":              "micode-desktop",
	"xiaomi-mimo-ai":            "micode-desktop",
	"augment-code":              "augment",
	"hermes-agent":              "hermes",
	"zed-agent":                 "zed",
	"command-code":              "commandcode",
	"cherry-studio":             "cherrystudio",
	"lm-studio":                 "lmstudio",
	"minimax-code":              "mcode",
	"muse-code":                 "muse",
	"mistral-vibe":              "vibe",
	"oh-my-pi":                  "omp",
}

// agentDisplayNames maps canonical storage slugs to clean, accurate display names
// matching each client's actual surface (inspired by Splitrail & tokscale-core).
var agentDisplayNames = map[string]string{
	"claude":                "Claude Code",
	"codex":                 "Codex",
	"antigravity":           "Antigravity",
	"antigravity-cli":       "Antigravity CLI",
	"antigravity-extension": "Antigravity IDE Extension",
	"opencode":              "OpenCode",
	"opencodereview":        "OpenCodeReview",
	"pi":                    "Pi Agent",
	"omp":                   "Oh My Pi",
	"gemini":                "Gemini CLI",
	"qwen":                  "Qwen Code",
	"cline":                 "Cline",
	"roocode":               "Roo Code",
	"kilocode":              "Kilo Code",
	"kilo":                  "Kilo CLI",
	"copilot":               "GitHub Copilot CLI",
	"github-copilot":        "GitHub Copilot",
	"dsh":                   "DeepSeek Harness",
	"grok":                  "Grok",
	"cursor":                "Cursor",
	"kimi":                  "Kimi CLI",
	"devin-cli":             "Devin CLI",
	"devin-desktop":         "Devin Desktop",
	"micode":                "MiMo Code",
	"micode-desktop":        "MiMo Desktop",
	"amp":                   "Amp",
	"droid":                 "Droid",
	"openclaw":              "OpenClaw",
	"mux":                   "Mux",
	"crush":                 "Crush",
	"hermes":                "Hermes Agent",
	"goose":                 "Goose",
	"codebuff":              "Codebuff",
	"zed":                   "Zed Agent",
	"kiro":                  "Kiro",
	"trae":                  "Trae",
	"warp":                  "Warp",
	"augment":               "Augment Code",
	"commandcode":           "Command Code",
	"junie":                 "Junie",
	"zcode":                 "ZCode",
	"codebuddy":             "CodeBuddy",
	"workbuddy":             "WorkBuddy",
	"cherrystudio":          "Cherry Studio",
	"mcode":                 "MiniMax Code",
	"lmstudio":              "LM Studio",
	"muse":                  "Muse Code",
	"vibe":                  "Mistral Vibe",
	"qoder":                 "Qoder",
	"piebald":               "Piebald",
	"zoo-code":              "Zoo Code",
}

// NormalizeAgentID converts raw or display agent strings into canonical lowercase
// storage slugs without merging distinct product surfaces (e.g. CLI vs Desktop vs IDE Extension).
func NormalizeAgentID(raw string) string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return ""
	}
	cleaned = strings.Join(strings.Fields(cleaned), "-")
	cleaned = strings.ReplaceAll(cleaned, "_", "-")
	if canon, ok := agentFormatAliases[cleaned]; ok {
		return canon
	}
	return cleaned
}

// DisplayAgentName returns the standardized human-readable display name for an agent ID.
func DisplayAgentName(id string) string {
	canon := NormalizeAgentID(id)
	if canon == "" {
		return ""
	}
	if label, ok := agentDisplayNames[canon]; ok {
		return label
	}
	parts := strings.Split(canon, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		switch p {
		case "cli", "ide", "ai":
			parts[i] = strings.ToUpper(p)
		default:
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

// IsLegacyMergedAntigravitySurface reports whether canonical agent ID is one of the
// surfaces previously collapsed into `antigravity` by older collector versions.
func IsLegacyMergedAntigravitySurface(agentID string) bool {
	return agentID == "antigravity-cli" || agentID == "antigravity-extension"
}
