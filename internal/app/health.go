package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Health check types of a service (Service.Check, JSON "health"). Without
// one a service with a port gets an HTTP GET on health_path (a TCP service
// a TCP connect) and a worker none: healthy once it has run for a while.
//
// health_path stays the short form of an HTTP check. When both are set,
// health.path wins; an empty health.path takes health_path, and
// health_path then mirrors health.path (empty for the other types), so a
// client reading only health_path sees the path in force.
const (
	CheckHTTP    = "http"
	CheckTCP     = "tcp"
	CheckGRPC    = "grpc"
	CheckCommand = "command"
)

// CheckTypes are the accepted health check types.
var CheckTypes = []string{CheckHTTP, CheckTCP, CheckGRPC, CheckCommand}

// HealthCheck is a service's own health check, rendered as a Nomad service
// check in Consul (render/render.go): the edge routes only to instances
// whose check passes, and a deploy waits for it.
type HealthCheck struct {
	// Type: http (default), tcp, grpc (the gRPC health protocol) or
	// command (run in the container, healthy on exit 0).
	Type string `json:"type,omitempty"`
	// Path of an HTTP check (default health_path, else /). Healthy on any
	// 2xx answer.
	Path string `json:"path,omitempty"`
	// Headers sent with an HTTP check (X-Forwarded-Proto: https is always
	// sent unless set here); Host replaces the Host header.
	Headers map[string]string `json:"headers,omitempty"`
	Host    string            `json:"host,omitempty"`
	// GRPCService is the service name asked of the gRPC health protocol
	// (empty: the server as a whole).
	GRPCService string `json:"grpc_service,omitempty"`
	// Command of a command check, run in the container without a shell
	// (["/bin/sh", "-c", "..."] for one).
	Command []string `json:"command,omitempty"`
	// Interval between checks ("10s"; 2s-5m, default 10s) and the
	// timeout of one ("3s"; 1s-1m, below the interval, default 3s).
	Interval string `json:"interval,omitempty"`
	Timeout  string `json:"timeout,omitempty"`
	// Failures: consecutive failed checks after which the instance is
	// restarted (1-20). Unset: a failing instance only leaves the edge's
	// rotation, as without a health check of its own.
	Failures int `json:"failures,omitempty"`
	// Grace: how long after a start failures do not count towards a
	// restart ("30s"; 0-30m, default 30s; only with failures).
	Grace string `json:"grace,omitempty"`
}

// Health check defaults and bounds.
const (
	CheckDefaultInterval = 10 * time.Second
	CheckDefaultTimeout  = 3 * time.Second
	CheckDefaultGrace    = 30 * time.Second
	CheckMinInterval     = 2 * time.Second
	CheckMaxInterval     = 5 * time.Minute
	CheckMinTimeout      = time.Second
	CheckMaxTimeout      = time.Minute
	CheckMaxGrace        = 30 * time.Minute
	CheckMaxFailures     = 20
)

// Kind is the check's type (http when unset).
func (h *HealthCheck) Kind() string {
	if h.Type == "" {
		return CheckHTTP
	}
	return h.Type
}

// Every is the time between checks.
func (h *HealthCheck) Every() time.Duration { return durOr(h.Interval, CheckDefaultInterval) }

// Wait is the timeout of one check.
func (h *HealthCheck) Wait() time.Duration { return durOr(h.Timeout, CheckDefaultTimeout) }

// GracePeriod is how long after a start failures do not count.
func (h *HealthCheck) GracePeriod() time.Duration {
	if d, err := time.ParseDuration(h.Grace); err == nil && h.Grace != "" {
		return d
	}
	return CheckDefaultGrace
}

// CheckKind names the service's check type: http, tcp, grpc, command or
// "" (none: a worker without a check).
func (sv *Service) CheckKind() string {
	switch {
	case sv.Check != nil:
		return sv.Check.Kind()
	case sv.Port == 0:
		return ""
	case sv.TCPPort > 0:
		return CheckTCP
	case sv.UDPPort > 0:
		return "" // UDP only: no check unless the service has its own
	}
	return CheckHTTP
}

// normalizeHealth folds health_path into health (see CheckHTTP).
func (sv *Service) normalizeHealth() {
	h := sv.Check
	if h == nil {
		return
	}
	if h.Type == CheckHTTP {
		h.Type = "" // the default
	}
	if h.Kind() != CheckHTTP {
		sv.Health = ""
		return
	}
	if h.Path == "" {
		h.Path = sv.Health
	}
	if h.Path == "" {
		h.Path = "/"
	}
	sv.Health = h.Path
}

var (
	checkPathRe   = regexp.MustCompile(`^/[^\s\x00-\x1f\x7f]{0,500}$`)
	headerNameRe  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	grpcServiceRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
)

func (sv *Service) validateHealth(pre string) []error {
	h := sv.Check
	if h == nil {
		if sv.Port > 0 && !sv.Layer4() && !strings.HasPrefix(sv.Health, "/") {
			return []error{errors.New(pre + "health_path must start with /")}
		}
		return nil
	}
	pre += "health: "
	var errs []error
	kind := h.Kind()
	if !slices.Contains(CheckTypes, kind) {
		return []error{fmt.Errorf(pre+"type %q: one of %s", h.Type, strings.Join(CheckTypes, ", "))}
	}
	if kind != CheckCommand && sv.Port == 0 {
		errs = append(errs, errors.New(pre+"a "+kind+" check needs the service's port (a worker can use a command check)"))
	}
	if kind != CheckHTTP && (h.Path != "" || len(h.Headers) > 0 || h.Host != "") {
		errs = append(errs, errors.New(pre+"path, headers and host belong to an http check"))
	}
	if kind != CheckGRPC && h.GRPCService != "" {
		errs = append(errs, errors.New(pre+"grpc_service belongs to a grpc check"))
	}
	if kind != CheckCommand && len(h.Command) > 0 {
		errs = append(errs, errors.New(pre+"command belongs to a command check"))
	}
	switch kind {
	case CheckHTTP:
		if h.Path != "" && !checkPathRe.MatchString(h.Path) {
			errs = append(errs, errors.New(pre+"path must start with / and have no spaces"))
		}
		if len(h.Headers) > 20 {
			errs = append(errs, errors.New(pre+"headers: at most 20"))
		}
		for k, v := range h.Headers {
			if !headerNameRe.MatchString(k) || strings.EqualFold(k, "Host") {
				errs = append(errs, fmt.Errorf(pre+"header %q: letters, digits and dashes (Host is set with host)", k))
			}
			if len(v) > 1024 || strings.ContainsAny(v, "\r\n\x00") {
				errs = append(errs, fmt.Errorf(pre+"header %s: a single line of at most 1024 characters", k))
			}
		}
		if h.Host != "" && (len(h.Host) > 253 || strings.ContainsAny(h.Host, " /\r\n\x00")) {
			errs = append(errs, errors.New(pre+"host: a host name, optionally with :port"))
		}
	case CheckGRPC:
		if !grpcServiceRe.MatchString(h.GRPCService) {
			errs = append(errs, errors.New(pre+"grpc_service: a gRPC service name like my.pkg.Service"))
		}
	case CheckCommand:
		switch {
		case len(h.Command) == 0:
			errs = append(errs, errors.New(pre+"command: what to run in the container, e.g. [\"pg_isready\"] or [\"/bin/sh\", \"-c\", \"test -f /tmp/ok\"]"))
		case len(h.Command) > 64:
			errs = append(errs, errors.New(pre+"command: at most 64 arguments"))
		case h.Command[0] == "":
			errs = append(errs, errors.New(pre+"command: the first argument is the program"))
		}
		for _, c := range h.Command {
			if strings.ContainsRune(c, 0) || len(c) > 4096 {
				errs = append(errs, errors.New(pre+"invalid command"))
				break
			}
		}
	}
	every, wait := h.Every(), h.Wait()
	if h.Interval != "" {
		if d, err := time.ParseDuration(h.Interval); err != nil || d < CheckMinInterval || d > CheckMaxInterval {
			errs = append(errs, errors.New(pre+"interval: a duration from 2s to 5m, like 10s"))
		}
	}
	if h.Timeout != "" {
		if d, err := time.ParseDuration(h.Timeout); err != nil || d < CheckMinTimeout || d > CheckMaxTimeout {
			errs = append(errs, errors.New(pre+"timeout: a duration from 1s to 1m, like 3s"))
		}
	}
	if wait >= every {
		errs = append(errs, errors.New(pre+"timeout must be shorter than the interval"))
	}
	if h.Failures < 0 || h.Failures > CheckMaxFailures {
		errs = append(errs, fmt.Errorf(pre+"failures: 1-%d", CheckMaxFailures))
	}
	if h.Grace != "" {
		if d, err := time.ParseDuration(h.Grace); err != nil || d < 0 || d > CheckMaxGrace {
			errs = append(errs, errors.New(pre+"grace: a duration from 0s to 30m, like 30s"))
		} else if h.Failures == 0 {
			errs = append(errs, errors.New(pre+"grace delays restarts after failed checks: set failures too"))
		}
	}
	return errs
}
