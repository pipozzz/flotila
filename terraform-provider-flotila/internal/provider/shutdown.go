package provider

import (
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// shutdownModel: how a service's instances stop (docs: Concepts, Graceful
// shutdown).
type shutdownModel struct {
	Timeout types.String `tfsdk:"timeout"`
	Signal  types.String `tfsdk:"signal"`
	Delay   types.String `tfsdk:"delay"`
}

type apiShutdown struct {
	Timeout string `json:"timeout,omitempty"`
	Signal  string `json:"signal,omitempty"`
	Delay   string `json:"delay,omitempty"`
}

func shutdownSchema() schema.Attribute {
	return schema.SingleNestedAttribute{Optional: true,
		Description: "How an instance stops (docs: Concepts, Graceful shutdown): it leaves the edge, waits delay, gets signal, and is killed after timeout.",
		Attributes: map[string]schema.Attribute{
			"timeout": schema.StringAttribute{Optional: true,
				Description: "How long the app may take to exit after the signal before it is killed (Nomad's kill_timeout), 1s-30m; default 5s. Nomad clients cap it at their max_kill_timeout (bootstrap.sh sets 30m)."},
			"signal": schema.StringAttribute{Optional: true,
				Description: "Signal sent to the app task first: SIGTERM (default), SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2 or SIGWINCH."},
			"delay": schema.StringAttribute{Optional: true,
				Description: "Wait between leaving the edge's rotation and the signal (the group's shutdown_delay), 0-5m; default none."},
		}}
}

func shutdownBody(s *shutdownModel) map[string]any {
	m := map[string]any{}
	for k, v := range map[string]types.String{"timeout": s.Timeout, "signal": s.Signal, "delay": s.Delay} {
		if t := strings.TrimSpace(v.ValueString()); t != "" {
			m[k] = t
		}
	}
	return m
}

// sigName is a signal as the API stores it (SIGQUIT for quit).
func sigName(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if s != "" && !strings.HasPrefix(s, "SIG") {
		s = "SIG" + s
	}
	return s
}

// shutdownState keeps the configured spelling of the signal (normalized
// by the API).
func shutdownState(a *apiShutdown, prior *shutdownModel) *shutdownModel {
	if a == nil {
		if prior != nil && shutdownBodyEmpty(prior) {
			return prior // an empty block: the API keeps none
		}
		return nil
	}
	if prior == nil {
		prior = &shutdownModel{Timeout: types.StringNull(), Signal: types.StringNull(), Delay: types.StringNull()}
	}
	s := &shutdownModel{Timeout: optString(a.Timeout, prior.Timeout), Signal: optString(a.Signal, prior.Signal), Delay: optString(a.Delay, prior.Delay)}
	if a.Signal != "" && sigName(prior.Signal.ValueString()) == a.Signal {
		s.Signal = prior.Signal
	}
	return s
}

func shutdownBodyEmpty(s *shutdownModel) bool { return len(shutdownBody(s)) == 0 }
