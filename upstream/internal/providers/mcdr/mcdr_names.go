package mcdr

// MCDR plugin IDs are not Python distribution names. Every underscore
// matters. See https://docs.mcdreforged.com/en/latest/plugin_dev/metadata.html#id.
func validPluginID(id string) bool {
	if id == "" || len(id) > 64 || id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for _, r := range id[1:] {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}
