package globals

// ConfigFile is the config file path selected via the root --config flag,
// recorded by the root command after flag parsing and before config load.
// Empty means no explicit selection; ResolveConfigFile derives the default.
var ConfigFile string

// ResolveConfigFile returns the effective config file path — the single
// source of truth shared by the root command, config get/set, setup, and MCP
// config persistence: an explicit --config selection wins, named profiles
// use ludus-<profile>.yaml, and the default profile uses ludus.yaml in the
// current directory.
func ResolveConfigFile() string {
	if ConfigFile != "" {
		return ConfigFile
	}
	if Profile != "" {
		return "ludus-" + Profile + ".yaml"
	}
	return "ludus.yaml"
}
