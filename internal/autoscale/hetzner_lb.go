package autoscale

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
)

// The parts of the Hetzner Cloud API the edge entry uses (server/
// edgeentry.go): a load balancer whose targets are the edge nodes, or a
// floating IP assigned to one of them. Servers are matched to Nomad nodes
// by their public IPv4.

// CloudServer is a server of the project with its addresses.
type CloudServer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PublicIP string `json:"public_ip,omitempty"`
}

// ServersByIP lists every server of the project by public IPv4.
func (h *Hetzner) ServersByIP(ctx context.Context) (map[string]CloudServer, error) {
	out := map[string]CloudServer{}
	for page := 1; ; page++ {
		var r struct {
			Servers []struct {
				ID        int64  `json:"id"`
				Name      string `json:"name"`
				PublicNet struct {
					IPv4 *struct {
						IP string `json:"ip"`
					} `json:"ipv4"`
				} `json:"public_net"`
			} `json:"servers"`
			Meta struct {
				Pagination struct {
					NextPage *int `json:"next_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		q := url.Values{"per_page": {"50"}, "page": {strconv.Itoa(page)}}
		if err := h.do(ctx, "GET", "/servers?"+q.Encode(), nil, &r); err != nil {
			return nil, err
		}
		for _, s := range r.Servers {
			if s.PublicNet.IPv4 != nil && s.PublicNet.IPv4.IP != "" {
				out[s.PublicNet.IPv4.IP] = CloudServer{ID: strconv.FormatInt(s.ID, 10), Name: s.Name, PublicIP: s.PublicNet.IPv4.IP}
			}
		}
		if r.Meta.Pagination.NextPage == nil {
			return out, nil
		}
	}
}

// LoadBalancer is the state of a Hetzner load balancer.
type LoadBalancer struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	PublicIP  string      `json:"public_ip,omitempty"`
	PrivateIP string      `json:"private_ip,omitempty"` // in its (first) network
	Targets   []LBTarget  `json:"targets"`
	Services  []LBService `json:"services"`
}

// LBTarget is a server target and how its health checks go, by port.
type LBTarget struct {
	ServerID string            `json:"server_id"`
	Private  bool              `json:"use_private_ip"`
	Health   map[string]string `json:"health,omitempty"` // listen port -> healthy | unhealthy | unknown
}

// LBService forwards a port.
type LBService struct {
	Protocol      string `json:"protocol"`
	ListenPort    int    `json:"listen_port"`
	DestPort      int    `json:"destination_port"`
	ProxyProtocol bool   `json:"proxyprotocol"`
}

type hcloudLB struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	PublicNet struct {
		IPv4 struct {
			IP string `json:"ip"`
		} `json:"ipv4"`
	} `json:"public_net"`
	PrivateNet []struct {
		IP string `json:"ip"`
	} `json:"private_net"`
	Targets []struct {
		Type   string `json:"type"`
		Server *struct {
			ID int64 `json:"id"`
		} `json:"server"`
		UsePrivateIP bool `json:"use_private_ip"`
		HealthStatus []struct {
			ListenPort int    `json:"listen_port"`
			Status     string `json:"status"`
		} `json:"health_status"`
	} `json:"targets"`
	Services []LBService `json:"services"`
}

func (l hcloudLB) lb() *LoadBalancer {
	out := &LoadBalancer{ID: strconv.FormatInt(l.ID, 10), Name: l.Name, PublicIP: l.PublicNet.IPv4.IP, Targets: []LBTarget{}, Services: l.Services}
	if out.Services == nil {
		out.Services = []LBService{}
	}
	if len(l.PrivateNet) > 0 {
		out.PrivateIP = l.PrivateNet[0].IP
	}
	for _, t := range l.Targets {
		if t.Type != "server" || t.Server == nil {
			continue // label selectors and IPs are not ours
		}
		lt := LBTarget{ServerID: strconv.FormatInt(t.Server.ID, 10), Private: t.UsePrivateIP, Health: map[string]string{}}
		for _, h := range t.HealthStatus {
			lt.Health[strconv.Itoa(h.ListenPort)] = h.Status
		}
		out.Targets = append(out.Targets, lt)
	}
	return out
}

// GetLoadBalancer reads a load balancer by ID.
func (h *Hetzner) GetLoadBalancer(ctx context.Context, id string) (*LoadBalancer, error) {
	var r struct {
		LoadBalancer hcloudLB `json:"load_balancer"`
	}
	if err := h.do(ctx, "GET", "/load_balancers/"+url.PathEscape(id), nil, &r); err != nil {
		return nil, err
	}
	return r.LoadBalancer.lb(), nil
}

// CreateLoadBalancer makes one (type e.g. lb11) in a location, attached to
// the cluster's private network when network is set.
func (h *Hetzner) CreateLoadBalancer(ctx context.Context, name, typ, location, network string) (*LoadBalancer, error) {
	body := map[string]any{"name": name, "load_balancer_type": typ, "location": location,
		"algorithm": map[string]string{"type": "round_robin"}, "labels": map[string]string{"flotila": "edge"}}
	if network != "" {
		n, err := strconv.ParseInt(network, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("network: a Hetzner network ID, got %q", network)
		}
		body["network"] = n
	}
	var r struct {
		LoadBalancer hcloudLB `json:"load_balancer"`
	}
	if err := h.do(ctx, "POST", "/load_balancers", body, &r); err != nil {
		return nil, err
	}
	return r.LoadBalancer.lb(), nil
}

func (h *Hetzner) lbAction(ctx context.Context, id, action string, body any) error {
	return h.do(ctx, "POST", "/load_balancers/"+url.PathEscape(id)+"/actions/"+action, body, nil)
}

func serverRef(id string) (map[string]any, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("server ID %q", id)
	}
	return map[string]any{"id": n}, nil
}

// AddTarget adds a server; private: over the load balancer's network.
func (h *Hetzner) AddTarget(ctx context.Context, lb, server string, private bool) error {
	ref, err := serverRef(server)
	if err != nil {
		return err
	}
	return h.lbAction(ctx, lb, "add_target", map[string]any{"type": "server", "server": ref, "use_private_ip": private})
}

// RemoveTarget removes a server.
func (h *Hetzner) RemoveTarget(ctx context.Context, lb, server string) error {
	ref, err := serverRef(server)
	if err != nil {
		return err
	}
	return h.lbAction(ctx, lb, "remove_target", map[string]any{"type": "server", "server": ref})
}

func serviceBody(s LBService) map[string]any {
	return map[string]any{"protocol": s.Protocol, "listen_port": s.ListenPort, "destination_port": s.DestPort, "proxyprotocol": s.ProxyProtocol,
		"health_check": map[string]any{"protocol": "tcp", "port": s.DestPort, "interval": 10, "timeout": 5, "retries": 3}}
}

// AddService forwards a port (TCP, with a TCP health check on the target port).
func (h *Hetzner) AddService(ctx context.Context, lb string, s LBService) error {
	return h.lbAction(ctx, lb, "add_service", serviceBody(s))
}

// UpdateService changes the service on s.ListenPort.
func (h *Hetzner) UpdateService(ctx context.Context, lb string, s LBService) error {
	return h.lbAction(ctx, lb, "update_service", serviceBody(s))
}

// FloatingIP is a Hetzner floating IPv4 and the server it points at.
type FloatingIP struct {
	ID       string `json:"id"`
	IP       string `json:"ip"`
	ServerID string `json:"server_id,omitempty"`
	Location string `json:"location,omitempty"`
}

// GetFloatingIP reads a floating IP by ID.
func (h *Hetzner) GetFloatingIP(ctx context.Context, id string) (*FloatingIP, error) {
	var r struct {
		FloatingIP struct {
			ID           int64  `json:"id"`
			IP           string `json:"ip"`
			Type         string `json:"type"`
			Server       *int64 `json:"server"`
			HomeLocation struct {
				Name string `json:"name"`
			} `json:"home_location"`
		} `json:"floating_ip"`
	}
	if err := h.do(ctx, "GET", "/floating_ips/"+url.PathEscape(id), nil, &r); err != nil {
		return nil, err
	}
	f := r.FloatingIP
	if f.Type != "" && f.Type != "ipv4" {
		return nil, fmt.Errorf("floating IP %s is %s; an IPv4 one is needed", id, f.Type)
	}
	out := &FloatingIP{ID: strconv.FormatInt(f.ID, 10), IP: f.IP, Location: f.HomeLocation.Name}
	if f.Server != nil {
		out.ServerID = strconv.FormatInt(*f.Server, 10)
	}
	return out, nil
}

// AssignFloatingIP points the floating IP at a server.
func (h *Hetzner) AssignFloatingIP(ctx context.Context, id, server string) error {
	n, err := strconv.ParseInt(server, 10, 64)
	if err != nil {
		return fmt.Errorf("server ID %q", server)
	}
	return h.do(ctx, "POST", "/floating_ips/"+url.PathEscape(id)+"/actions/assign", map[string]any{"server": n}, nil)
}
