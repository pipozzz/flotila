package app

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

// Autoscaling on custom metrics: a service's autoscale.metric is a target
// per instance on one more number next to CPU, memory and requests:
//
//   - query: one of the app's own metrics (Metrics, a MetricQuery without
//     "by"), read by the autoscaler's Prometheus with flotila_app set by
//     the control plane, like a chart;
//   - queue: the depth of a queue in a linked database: a redis/valkey key
//     (a list's length, or a stream's, sorted set's or set's size) or a
//     rabbitmq queue's messages. The control plane reads it through exec
//     in the database's task (the insights paths) and exports it on its
//     own /metrics as flotila_autoscale_queue_depth, which the same
//     Prometheus scrapes (render/scaling.go, server/scalequeues.go).
//
// Totals (a queue's depth; a query's rate or sum) are divided by the
// service's running instances; averages, maxima and quantiles are taken as
// they are (already per instance).

// AutoscaleMetric is a target on a custom metric or a queue depth.
type AutoscaleMetric struct {
	Query *MetricQuery    `json:"query,omitempty"`
	Queue *AutoscaleQueue `json:"queue,omitempty"`
	// Target per instance: the autoscaler keeps value/instances near it.
	Target float64 `json:"target"`
}

// AutoscaleQueue is a queue in a database the app links.
type AutoscaleQueue struct {
	// Database: the linked database's name (redis, valkey or rabbitmq).
	Database string `json:"database"`
	// Name: the redis key or the rabbitmq queue (in the vhost named like
	// the database).
	Name string `json:"name"`
}

// QueueKind: a database kind a queue depth is read from.
func QueueKind(kind string) bool { return RedisLike(kind) || kind == "rabbitmq" }

// queueNameRe: redis keys and rabbitmq queue names the way queue
// libraries write them (sidekiq "queue:default", bull "bull:mail:wait",
// celery "celery", "orders.created").
var queueNameRe = regexp.MustCompile(`^[A-Za-z0-9._:/@{}#+-]{1,200}$`)

// AutoscaleTargetMax bounds a metric target.
const AutoscaleTargetMax = 1e12

// PerInstance: the value is a total the check divides by the instances.
func (m *AutoscaleMetric) PerInstance() bool {
	return m.Queue != nil || (m.Query != nil && (m.Query.Func == MetricRate || m.Query.Func == MetricSum))
}

// Describe says in words what the target reads.
func (m *AutoscaleMetric) Describe() string {
	switch {
	case m.Queue != nil:
		return fmt.Sprintf("queue %s in %s", m.Queue.Name, m.Queue.Database)
	case m.Query != nil:
		return m.Query.Describe()
	}
	return ""
}

func (m *AutoscaleMetric) validate(pre string) []error {
	pre += "metric: "
	var errs []error
	if math.IsNaN(m.Target) || m.Target <= 0 || m.Target > AutoscaleTargetMax {
		errs = append(errs, errors.New(pre+"target: a number above 0 (per instance)"))
	}
	switch {
	case (m.Query == nil) == (m.Queue == nil):
		errs = append(errs, errors.New(pre+"set query (one of the app's metrics) or queue (a queue's depth), not both"))
	case m.Query != nil:
		if err := m.Query.Validate(); err != nil {
			errs = append(errs, errors.New(pre+"query: "+err.Error()))
		} else if m.Query.By != "" {
			errs = append(errs, errors.New(pre+"query: by: a scaling target reads one number; leave by out"))
		}
	case m.Queue != nil:
		if !segRe.MatchString(m.Queue.Database) {
			errs = append(errs, errors.New(pre+"queue: database: the name of a linked redis, valkey or rabbitmq database"))
		}
		if !queueNameRe.MatchString(m.Queue.Name) {
			errs = append(errs, errors.New(pre+"queue: name: the redis key or rabbitmq queue, up to 200 of letters, digits and . _ : / @ { } # + -"))
		}
	}
	return errs
}

// QueueLink is the app's link to the queue's database (nil: none).
func (a *App) QueueLink(q *AutoscaleQueue) *DBLink {
	for i := range a.Databases {
		l := &a.Databases[i]
		if l.Name == q.Database || l.DB == q.Database || strings.HasSuffix(l.DB, Sep+q.Database) {
			return l
		}
	}
	return nil
}

// validateScaleMetrics checks what a metric target needs of the app: a
// service with metrics, or a link to the queue's database.
func (a *App) validateScaleMetrics() []error {
	var errs []error
	for _, sv := range a.Services {
		if sv.Autoscale == nil || sv.Autoscale.Metric == nil {
			continue
		}
		m, pre := sv.Autoscale.Metric, "service "+sv.Name+": autoscale: metric: "
		if q := m.Query; q != nil {
			if q.Service != "" {
				if o := a.Service(q.Service); o == nil || o.Metrics == nil {
					errs = append(errs, fmt.Errorf(pre+"query: service %q: no such service with metrics", q.Service))
				}
			} else if !a.ScrapesMetrics() {
				errs = append(errs, errors.New(pre+"query: no service of the app has metrics (a service's metrics: port and path)"))
			}
		}
		if q := m.Queue; q != nil && segRe.MatchString(q.Database) {
			l := a.QueueLink(q)
			switch {
			case l == nil:
				errs = append(errs, fmt.Errorf(pre+"queue: database %q: link it to the app first", q.Database))
			case l.Kind != "" && !QueueKind(l.Kind):
				errs = append(errs, fmt.Errorf(pre+"queue: database %q is %s: queue depths are read from redis, valkey and rabbitmq", q.Database, l.Kind))
			}
		}
	}
	return errs
}

// dropUnlinkedQueues removes queue targets on databases the app no longer
// links (a copy into another environment without them); a service left
// without targets keeps its minimum as a fixed count.
func (a *App) dropUnlinkedQueues() {
	for i := range a.Services {
		sv := &a.Services[i]
		as := sv.Autoscale
		if as == nil || as.Metric == nil || as.Metric.Queue == nil || a.QueueLink(as.Metric.Queue) != nil {
			continue
		}
		c := *as
		c.Metric = nil
		if c.CPU == 0 && c.Memory == 0 && c.RPS == 0 {
			sv.Count = max(sv.Count, as.Min)
			sv.Autoscale = nil
		} else {
			sv.Autoscale = &c
		}
	}
}
