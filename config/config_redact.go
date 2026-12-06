package config

// RedactedValue replaces a secret setting in configuration output.
const RedactedValue = "********"

// Secret reports whether a setting holds a credential that output must mask.
func Secret(key string) bool {
	item, ok := settingFor(key)
	return ok && item.secret
}

// Redacted returns value with every secret setting masked, so the output is
// safe to share. A caller that needs one secret reads that setting by its exact
// key instead.
func Redacted(value any) any {
	switch value := value.(type) {
	case *Values:
		if value == nil {
			return value
		}
		copied := *value
		redactValues(&copied)
		return &copied
	case CurseForge:
		values := Values{CurseForge: value}
		redactValues(&values)
		return values.CurseForge
	default:
		return value
	}
}

// redactValues masks the non-empty secret fields reachable from values in
// place. An empty secret keeps its empty value, which selects the fallback.
func redactValues(values *Values) {
	for _, item := range settings {
		if !item.secret {
			continue
		}
		selected := item.get(values)
		if selected == nil || *selected == "" {
			continue
		}
		item.set(values, RedactedValue)
	}
}
