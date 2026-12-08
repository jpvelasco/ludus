package anywhere

// Plan is the resolved Anywhere deployment a dry run previews. It is built
// from the same values Deploy uses, with no AWS calls and no IP detection.
type Plan struct {
	Region       string
	FleetName    string
	LocationName string
	ComputeName  string
	// IPAddress is empty when it will be auto-detected at deploy time.
	IPAddress  string
	ServerPort int
	// AWSProfile is the wrapper profile; empty means the default credential chain.
	AWSProfile string
	Tags       map[string]string
}

// Plan returns the resolved Anywhere deployment without calling AWS.
func (d *Deployer) Plan() Plan {
	return Plan{
		Region:       d.opts.Region,
		FleetName:    d.opts.FleetName,
		LocationName: d.opts.gameLiftLocationName(),
		ComputeName:  hostComputeName(),
		IPAddress:    d.opts.IPAddress,
		ServerPort:   d.opts.ServerPort,
		AWSProfile:   d.opts.AWSProfile,
		Tags:         d.resourceTags(),
	}
}
