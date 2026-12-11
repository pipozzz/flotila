package server

import (
	"fmt"

	"github.com/pipozzz/flotila/internal/app"
)

// tcpPorts maps the edge TCP ports in use to the app that holds each one.
// except is left out (the app being saved).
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
			if sv.TCPPort > 0 {
				used[sv.TCPPort] = id
			}
		}
	}
	return used, nil
}

// checkTCPPorts refuses a tcp_port another app already publishes: the edge
// listens once per port.
func (s *Server) checkTCPPorts(a *app.App) error {
	var mine []int
	for _, sv := range a.Services {
		if sv.TCPPort > 0 {
			mine = append(mine, sv.TCPPort)
		}
	}
	if len(mine) == 0 {
		return nil
	}
	used, err := s.tcpPorts(a.ID)
	if err != nil {
		return err
	}
	for _, p := range mine {
		if other, ok := used[p]; ok {
			return fmt.Errorf("tcp_port %d is used by %s", p, other)
		}
	}
	return nil
}

var errNoTCPPort = fmt.Errorf("no free tcp_port left (%d-%d)", app.TCPPortMin, app.TCPPortMax)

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
