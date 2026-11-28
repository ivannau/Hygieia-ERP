package billing

// Module is a fixture module.
type Module struct{}

// Requires lists the modules that must start before this one.
func (m *Module) Requires() []string { return []string{"org", "party"} }
