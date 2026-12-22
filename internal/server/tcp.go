package server

import (
	"fmt"

	"github.com/pipozzz/flotila/internal/app"
)

// tcpPorts maps the edge ports in use (tcp_port and udp_port: one range,
// a port belongs to one service whatever its protocol) to the app that
// holds each one. except is left out (the app being saved).
func (s *Server) tcpPorts(except string) (map[int]string, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	used := map[int]string{}
	for _, id := range ids {
		if id == except {
			continue
		}
		a, err := s.store.Get(id)
		if err != nil {
			continue // deleted meanwhile
		}
		for _, sv := range a.Services {
			for _, p := range sv.EdgePorts() {
				used[p.Port] = id
			}
		}
	}
	return used, nil
}

// checkTCPPorts refuses a tcp_port or udp_port another app already
// publishes: the edge listens once per port.
func (s *Server) checkTCPPorts(a *app.App) error {
	var mine []app.EdgePort
	for _, sv := range a.Services {
		mine = append(mine, sv.EdgePorts()...)
	}
	if len(mine) == 0 {
		return nil
	}
	used, err := s.tcpPorts(a.ID)
	if err != nil {
		return err
	}
	for _, p := range mine {
		if other, ok := used[p.Port]; ok {
			return fmt.Errorf("%s %d is used by %s", p.Field(), p.Port, other)
		}
	}
	return nil
}

var errNoTCPPort = fmt.Errorf("no free edge port left for tcp_port or udp_port (%d-%d)", app.TCPPortMin, app.TCPPortMax)

// freeTCPPort picks the lowest port not in used and marks it used.
func freeTCPPort(used map[int]string, owner string) (int, error) {
	for p := app.TCPPortMin; p <= app.TCPPortMax; p++ {
		if _, ok := used[p]; !ok {
			used[p] = owner
			return p, nil
		}
	}
	return 0, errNoTCPPort
}
