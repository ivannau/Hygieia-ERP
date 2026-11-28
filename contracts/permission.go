package contracts

// Permission is a capability a module contributes to the registry. The key
// format is "<module>.<resource>.<action>"; the registry rejects duplicates, so
// two modules can never claim the same capability.
type Permission struct {
	Key         string `json:"key"`
	Description string `json:"description"`
}
