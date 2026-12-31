package driver

var spawnEnvExceptions = map[SeatID]map[string]struct{}{
	"codex":   {},
	"gemini":  {},
	"claude":  {"CLAUDE_CODE_OAUTH_TOKEN": {}},
	"copilot": {},
}
