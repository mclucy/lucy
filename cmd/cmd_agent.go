package cmd

import (
	"os"
	"strings"
)

// agentEnvironmentDetectors recognize coding-agent harnesses from the process
// environment. Reference: Cloudflare's CLI
// https://github.com/cloudflare/cf/blob/main/packages/cli/src/lib/agent-context.ts
var agentEnvironmentDetectors = []func() bool{
	func() bool { return agentExact("OPENCODE", "1") },
	func() bool { return agentValue("QWEN_CODE_SESSION_ID") != "" },
	func() bool {
		return agentExact("PI_CODING_AGENT", "true") || agentValue("AI_AGENT") == "pi"
	},
	func() bool {
		return agentExact("OMPCODE", "1") ||
			agentValue("PI_SESSION_FILE") != "" ||
			agentValue("PI_SESSION_ID") != ""
	},
	func() bool { return agentExact("DSH_SHELL", "1") },
	func() bool { return agentExact("CURSOR_AGENT", "1") },
	func() bool { return agentExact("CLAUDECODE", "1") },
	func() bool { return agentValue("CODEX_THREAD_ID") != "" },
	func() bool { return agentValue("AMP_CURRENT_THREAD_ID") != "" },
	func() bool { return agentExact("GEMINI_CLI", "1") },
	func() bool { return agentExact("AUGMENT_AGENT", "1") },
	func() bool {
		return agentExact("CRUSH", "1") || agentValue("AI_AGENT") == "crush"
	},
	func() bool {
		return agentValue("AI_AGENT") == "github_copilot_vscode_agent" ||
			agentExact("COPILOT_AGENT", "1")
	},
	func() bool { return agentValue("OZ_RUN_ID") != "" },
}

// agentDetected reports whether any supported agent harness is present.
func agentDetected() bool {
	for _, detect := range agentEnvironmentDetectors {
		if detect() {
			return true
		}
	}
	return false
}

func agentValue(name string) string {
	raw := strings.TrimSpace(os.Getenv(name))
	switch strings.ToLower(raw) {
	case "", "0", "false", "no", "off":
		return ""
	default:
		return raw
	}
}

func agentExact(name, expected string) bool {
	return os.Getenv(name) == expected
}
