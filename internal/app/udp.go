package app

// Layer4 reports whether the edge publishes the service as raw TCP or UDP
// (tcp_port, udp_port) rather than as HTTP on its domains.
func (sv *Service) Layer4() bool { return sv.TCPPort > 0 || sv.UDPPort > 0 }

// EdgePort is a port every edge node listens on for a service.
type EdgePort struct {
	Proto string // "tcp" or "udp"
	Port  int
}

// Field is the service setting that holds the port.
func (p EdgePort) Field() string { return p.Proto + "_port" }

// EdgePorts lists the service's edge ports: TCP and UDP share one range,
// and each port belongs to a single service of the cluster.
func (sv *Service) EdgePorts() []EdgePort {
	var out []EdgePort
	if sv.TCPPort > 0 {
		out = append(out, EdgePort{"tcp", sv.TCPPort})
	}
	if sv.UDPPort > 0 {
		out = append(out, EdgePort{"udp", sv.UDPPort})
	}
	return out
}
