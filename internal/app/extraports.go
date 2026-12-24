package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ExtraPort is one more port the service's app task listens on next to
// Port (SMTP next to a web UI, an RTMP ingest, an admin listener): its own
// Consul service ExtraConsulName, reachable by the service address
// references ${{app.<svc>--<name>.HOSTPORT}}, optionally published at the
// edge as raw TCP or UDP. No domain and no health check of its own: the
// service's check covers the task.
type ExtraPort struct {
	Name    string      `json:"name"`
	Port    int         `json:"port"`
	TCPPort EdgePortNum `json:"tcp_port,omitempty"`
	UDPPort EdgePortNum `json:"udp_port,omitempty"`
}

// MaxExtraPorts is how many extra ports one service may have.
const MaxExtraPorts = 10

// EdgePortNum is an edge port setting (tcp_port, udp_port): a port of
// TCPPortMin-TCPPortMax, or AutoPort ("auto" in JSON), which the save
// replaces with a free port of the range (a template cannot know one).
type EdgePortNum int

// AutoPort is "auto": a free edge port picked at save.
const AutoPort EdgePortNum = -1

// AutoPortValue is how AutoPort reads in JSON and YAML.
const AutoPortValue = "auto"

// MarshalJSON writes AutoPort as "auto", other ports as numbers.
func (p EdgePortNum) MarshalJSON() ([]byte, error) {
	if p == AutoPort {
		return []byte(`"` + AutoPortValue + `"`), nil
	}
	return []byte(strconv.Itoa(int(p))), nil
}

// UnmarshalJSON takes a number, "auto" or a number as a string (a
// template's parameter).
func (p *EdgePortNum) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		v = strings.TrimSpace(v)
		if strings.EqualFold(v, AutoPortValue) {
			*p = AutoPort
			return nil
		}
		if v == "" {
			*p = 0
			return nil
		}
		s = v
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("an edge port is a number of %d-%d or %q", TCPPortMin, TCPPortMax, AutoPortValue)
	}
	*p = EdgePortNum(n)
	return nil
}

// Set: a port or AutoPort.
func (p EdgePortNum) Set() bool { return p != 0 }

// Int is the port (0 while unset or still AutoPort).
func (p EdgePortNum) Int() int {
	if p < 0 {
		return 0
	}
	return int(p)
}

// validEdgePort checks one edge port setting named field.
func validEdgePort(pre, field string, p EdgePortNum) error {
	if p == 0 || p == AutoPort {
		return nil
	}
	if p < TCPPortMin || p > TCPPortMax {
		return fmt.Errorf(pre+"%s must be %d-%d or %q", field, TCPPortMin, TCPPortMax, AutoPortValue)
	}
	return nil
}

// ExtraConsulName is the Consul service of extra port name of service svc:
// the service's own name, "--" and the port's (service names never hold
// "--", so it cannot be another service's).
func (a *App) ExtraConsulName(svc, name string) string {
	return a.ConsulName(svc) + Sep + name
}

// ExtraPort returns the named extra port of the service.
func (sv *Service) ExtraPort(name string) *ExtraPort {
	for i := range sv.ExtraPorts {
		if sv.ExtraPorts[i].Name == name {
			return &sv.ExtraPorts[i]
		}
	}
	return nil
}

// SplitExtraRef splits a reference's service part "web--smtp" into the
// service and the extra port ("" when it names a service alone).
func SplitExtraRef(s string) (svc, port string) {
	if i := strings.Index(s, Sep); i >= 0 {
		return s[:i], s[i+len(Sep):]
	}
	return s, ""
}

// EdgePortSlot is an edge port setting of a service (its own tcp_port or
// udp_port, or an extra port's), for code that fills or replaces them.
type EdgePortSlot struct {
	Proto string // "tcp" or "udp"
	Extra string // the extra port's name; "" for the service's own
	Port  *EdgePortNum
}

// Field names the setting in messages.
func (s EdgePortSlot) Field() string {
	if s.Extra != "" {
		return "extra port " + s.Extra + ": " + s.Proto + "_port"
	}
	return s.Proto + "_port"
}

// EdgePortSlots lists every edge port setting of the service, set or not.
func (sv *Service) EdgePortSlots() []EdgePortSlot {
	out := []EdgePortSlot{{"tcp", "", &sv.TCPPort}, {"udp", "", &sv.UDPPort}}
	for i := range sv.ExtraPorts {
		ep := &sv.ExtraPorts[i]
		out = append(out, EdgePortSlot{"tcp", ep.Name, &ep.TCPPort}, EdgePortSlot{"udp", ep.Name, &ep.UDPPort})
	}
	return out
}

// HasAutoPort: some edge port of the app is still AutoPort.
func (a *App) HasAutoPort() bool {
	for i := range a.Services {
		for _, s := range a.Services[i].EdgePortSlots() {
			if *s.Port == AutoPort {
				return true
			}
		}
	}
	return false
}

// OldEdgePort is the port old had in the same setting (service, extra port
// and protocol), 0 without: an "auto" keeps its port across saves.
func OldEdgePort(old *App, svc string, s EdgePortSlot) int {
	if old == nil {
		return 0
	}
	sv := old.Service(svc)
	if sv == nil {
		return 0
	}
	for _, o := range sv.EdgePortSlots() {
		if o.Proto == s.Proto && o.Extra == s.Extra {
			return o.Port.Int()
		}
	}
	return 0
}

func (sv *Service) validateExtraPorts(pre string) []error {
	if len(sv.ExtraPorts) == 0 {
		return nil
	}
	var errs []error
	if len(sv.ExtraPorts) > MaxExtraPorts {
		errs = append(errs, fmt.Errorf(pre+"extra_ports: at most %d", MaxExtraPorts))
	}
	if sv.Port == 0 {
		errs = append(errs, errors.New(pre+"extra_ports need the service's port"))
	}
	seenName, seenPort := map[string]bool{}, map[int]bool{sv.Port: true}
	for _, ep := range sv.ExtraPorts {
		p := pre + "extra port " + ep.Name + ": "
		switch {
		case ValidSegment("extra port", ep.Name) != nil || len(ep.Name) > 20:
			errs = append(errs, fmt.Errorf(pre+"extra port name %q: lowercase letters, digits and single dashes, at most 20 characters", ep.Name))
		case seenName[ep.Name]:
			errs = append(errs, fmt.Errorf(pre+"extra port %s twice", ep.Name))
		}
		seenName[ep.Name] = true
		switch {
		case ep.Port < 1 || ep.Port > 65535:
			errs = append(errs, errors.New(p+"port must be 1-65535"))
		case seenPort[ep.Port]:
			errs = append(errs, fmt.Errorf(p+"port %d is the service's port or another extra port's", ep.Port))
		}
		seenPort[ep.Port] = true
		for _, e := range []error{validEdgePort(p, "tcp_port", ep.TCPPort), validEdgePort(p, "udp_port", ep.UDPPort)} {
			if e != nil {
				errs = append(errs, e)
			}
		}
		if ep.TCPPort > 0 && ep.TCPPort == ep.UDPPort {
			errs = append(errs, errors.New(p+"udp_port and tcp_port must differ"))
		}
	}
	return errs
}
