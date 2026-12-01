package attrib

import "io/fs"

// Sys holds the host access of the profiles.
type Sys struct {
	// Home is rooted at the home folder of the sampler user.
	Home fs.FS
	Run  Runner
}

// DefaultProfiles returns all profiles in match order.
func DefaultProfiles(sys Sys) ([]AgentProfile, []DriverProfile) {
	agents := []AgentProfile{NewGeneric(nil)}
	drivers := []DriverProfile{NewShell(), NewDetached()}
	return agents, drivers
}
