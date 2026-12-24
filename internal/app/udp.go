package app

// Layer4 reports whether the edge publishes the service as raw TCP or UDP
// (tcp_port, udp_port) rather than as HTTP on its domains.
func (sv *Service) Layer4() bool { return sv.TCPPort.Set() || sv.UDPPort.Set() }

// EdgePort is a port every edge node listens on for a service.
type EdgePort struct {
	Proto string // "tcp" or "udp"
	Port  int
	// Extra: the extra port it publishes ("" for the service's port);
	// Target: the port in the container.
	Extra  string
	Target int
}

// Field is the service setting that holds the port.
func (p EdgePort) Field() string {
	if p.Extra != "" {
		return "extra port " + p.Extra + " " + p.Proto + "_port"
	}
	return p.Proto + "_port"
}

// EdgePorts lists the service's edge ports (its own and its extra ports'):
// TCP and UDP share one range, and each port belongs to a single service
// of the cluster. Ports still "auto" are left out.
func (sv *Service) EdgePorts() []EdgePort {
	var out []EdgePort
	if sv.TCPPort > 0 {
		out = append(out, EdgePort{"tcp", int(sv.TCPPort), "", sv.Port})
	}
	if sv.UDPPort > 0 {
		out = append(out, EdgePort{"udp", int(sv.UDPPort), "", sv.Port})
	}
	for _, ep := range sv.ExtraPorts {
		if ep.TCPPort > 0 {
			out = append(out, EdgePort{"tcp", int(ep.TCPPort), ep.Name, ep.Port})
		}
		if ep.UDPPort > 0 {
			out = append(out, EdgePort{"udp", int(ep.UDPPort), ep.Name, ep.Port})
		}
	}
	return out
}
