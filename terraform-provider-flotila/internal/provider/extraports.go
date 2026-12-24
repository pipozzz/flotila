package provider

import (
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// extraPortModel: one more port of a service (its own Consul service,
// optionally at the edge).
type extraPortModel struct {
	Name    types.String `tfsdk:"name"`
	Port    types.Int64  `tfsdk:"port"`
	TCPPort types.Int64  `tfsdk:"tcp_port"`
	UDPPort types.Int64  `tfsdk:"udp_port"`
}

type apiExtraPort struct {
	Name    string `json:"name"`
	Port    int64  `json:"port"`
	TCPPort int64  `json:"tcp_port,omitempty"`
	UDPPort int64  `json:"udp_port,omitempty"`
}

func extraPortsSchema() schema.Attribute {
	return schema.ListNestedAttribute{Optional: true,
		Description: "More ports the service listens on next to port (at most 10): each is reachable inside the cluster by ${{app.<service>--<name>.HOSTPORT}} and optionally published at the edge as TCP or UDP. No domain or health check of their own (docs: Extra ports).",
		NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"name":     schema.StringAttribute{Required: true, Description: "The port's name: lowercase letters, digits and single dashes, at most 20 characters, unique in the service."},
			"port":     schema.Int64Attribute{Required: true, Description: "The port in the container (1-65535, not the service's port)."},
			"tcp_port": schema.Int64Attribute{Optional: true, Description: "Publish it as plain TCP on every edge node at this port (10000-10999, unique in the cluster)."},
			"udp_port": schema.Int64Attribute{Optional: true, Description: "Publish it as UDP on every edge node at this port (10000-10999, unique in the cluster)."},
		}}}
}

func extraPortsBody(eps []extraPortModel) []map[string]any {
	var out []map[string]any
	for _, ep := range eps {
		m := map[string]any{"name": ep.Name.ValueString(), "port": ep.Port.ValueInt64()}
		if p := intPtr(ep.TCPPort); p != nil && *p != 0 {
			m["tcp_port"] = *p
		}
		if p := intPtr(ep.UDPPort); p != nil && *p != 0 {
			m["udp_port"] = *p
		}
		out = append(out, m)
	}
	return out
}

func extraPortsState(as []apiExtraPort, prior []extraPortModel) []extraPortModel {
	var out []extraPortModel
	for i, ep := range as {
		p := extraPortModel{TCPPort: types.Int64Null(), UDPPort: types.Int64Null()}
		if i < len(prior) && prior[i].Name.ValueString() == ep.Name {
			p = prior[i]
		}
		out = append(out, extraPortModel{Name: types.StringValue(ep.Name), Port: types.Int64Value(ep.Port),
			TCPPort: optInt(ep.TCPPort, p.TCPPort), UDPPort: optInt(ep.UDPPort, p.UDPPort)})
	}
	if len(out) == 0 && prior != nil {
		out = []extraPortModel{}
	}
	return out
}
