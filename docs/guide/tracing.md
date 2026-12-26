# Tracing

Apps that use [OpenTelemetry](https://opentelemetry.io) send their spans
to the cluster: flotila gives every service the standard `OTEL_*` env, so
an app with an OpenTelemetry SDK (or zero-code instrumentation) needs no
settings of its own. **Traces** in the sidebar searches the traces by
project, environment, app, service, span name, errors, duration and time,
and shows one trace as a waterfall: every span with its service, timing,
attributes and errors. Log lines that carry a trace ID link to their
trace, and a trace links to its log lines (see [Central logs](/guide/logs)).

Tracing is optional: install it on the **Components** page (*Tracing* and
*Trace collector*) or with `TRACING=true deploy/install.sh`.

## How it works

| Part | Job (namespace `flotila-system`) | What it does |
|---|---|---|
| Collector | `flotila-trace-collector`, system job: [OpenTelemetry Collector](https://opentelemetry.io/docs/collector/) on every node | receives OTLP from the containers on its node and sends the spans to the store |
| Store | `flotila-traces`, one instance: [VictoriaTraces](https://docs.victoriametrics.com/victoriatraces/) | keeps the spans with their fields and searches them; Nomad service `flotila-traces` |

The collector listens on the node's Docker bridge address (the Nomad node
attribute `driver.docker.bridge_ip`, usually `172.17.0.1`): port 4318 for
OTLP over HTTP, 4317 for gRPC. Containers on the node reach it; other
machines do not. The host firewall bootstrap.sh sets up accepts traffic
from `docker0`; with your own firewall, allow those ports from the
containers. Spans wait in a memory queue while the store is away (restarts,
moves) and are retried for up to 5 minutes.

## The env of each service

While the trace collector job runs, every deploy sets in each service:

| Variable | Value |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://<the node's Docker bridge address>:4318` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` |
| `OTEL_SERVICE_NAME` | the app's name (`web` service), else `<app>-<service>` |
| `OTEL_RESOURCE_ATTRIBUTES` | `flotila.project`, `flotila.environment`, `flotila.app`, `flotila.service`, `deployment.environment.name` |

The app's own env wins: set any of them to send elsewhere or rename the
service, or `OTEL_SDK_DISABLED=true` to turn the SDK off. Apps deployed
before tracing was installed get the env with their next deploy (a
rollout of all apps does it at once); removing the collector leaves it
until then, and the SDKs only log failed exports.

The env does nothing by itself: the app needs OpenTelemetry. Examples of
zero-code instrumentation, added in the image:

- Node.js: `npm install @opentelemetry/auto-instrumentations-node` and
  `NODE_OPTIONS=--require @opentelemetry/auto-instrumentations-node/register`.
- Python: `pip install opentelemetry-distro opentelemetry-exporter-otlp`,
  `opentelemetry-bootstrap -a install`, and start with
  `opentelemetry-instrument python app.py`.
- Java: the [Java agent](https://opentelemetry.io/docs/zero-code/java/agent/)
  with `JAVA_TOOL_OPTIONS=-javaagent:/otel/opentelemetry-javaagent.jar`.
- Go, .NET, Ruby, PHP: their SDKs read the same env.

## Logs and traces

The log collector takes a trace ID from JSON log lines (fields `trace_id`,
`traceId`, `traceID`, `otelTraceID` or `trace.id`, 32 hex digits): such
lines show a *trace* link on the Logs page, and `GET /api/logs?trace=<id>`
finds them. Most OpenTelemetry logging bridges (pino, winston, structlog,
logback with the OpenTelemetry appender, Go's slog with otelslog) put the
trace ID into JSON lines.

Exceptions an app records on its spans (OpenTelemetry's `exception`
events) also become [error groups](/guide/logs#errors-from-traces) on the
app's Errors tab, next to the errors it prints, each linking to its trace.

## Service map

The client spans also draw the traced calls on each project's
[service map](/guide/service-map): which app calls which app, database
or external host, how often, and how many of the calls fail.

## Traces of the control plane

While the trace collector runs, flotila traces itself too: a slow API call
or a stuck background loop shows up as a waterfall instead of a hunt
through the logs. On the Traces page admins tick **Control plane** to see
them instead of the apps' traces.

- **One trace per API request**, named by its route pattern
  (`PUT /api/apps/{id}`), with the method, the status code and the kind of
  caller (`session`, `token`, `ci`, `hook`, …), never who.
- **One trace per background loop run** (`loop rollouts`), with the lease
  it took or missed.
- **Child spans** for each Nomad API call (method and path as a template:
  `GET /v1/job/{id}/allocations`, `GET /v1/var/flotila/apps/{path}`) and
  each outbound HTTP request (method and host only). The control plane
  reaches Consul only through Nomad's API, so those calls are Nomad spans.
  Calls a request makes from goroutines of its own are not traced.
- **Never** request or response bodies, query strings, header values,
  variable contents, user names or error texts.

**Sampling**: 10 % of the requests and loop runs are kept
(`FLOTILA_TRACE_SAMPLE=0.25` on the control plane changes it, `0` keeps
only the ones below), and always every request answered with a 5xx, every
loop run that logged an error, and everything that took over a second
(websockets and streamed answers excepted). An admin's request that fails
with any 4xx or 5xx is kept as well, because the UI links it.

**Cost**: with tracing off a request pays one atomic check. With it on,
spans wait in memory until their request ends, then go into a bounded
queue (512 traces) that one goroutine sends every 5 s as OTLP/HTTP JSON to
the collector on the replica's node (the Docker bridge address,
`FLOTILA_OTEL_HOST` in `deploy/jobs/flotila.nomad.hcl`, else the
container's default gateway). A full queue or an unreachable collector
drops spans, never slows a request. To send them elsewhere, set
`FLOTILA_OTEL_ENDPOINT=http://host:4318` (any OTLP/HTTP receiver); `off`
turns the control plane's traces off.

The spans carry the resource attributes `service.name=flotila`,
`service.version`, `service.instance.id` (the replica's allocation) and
`flotila.component=control-plane`, and no `flotila.project`. Apps send to
the same collector, so an app could send spans with that attribute too:
the view filters on it, it does not prove where a span came from (apps
cannot read it, only admins see it).

**Request IDs in the UI**: an admin's API answers carry the trace ID in
`X-Flotila-Trace` (also when the trace was not kept). A failed request
shows *Trace* next to its error, linking the waterfall.

**Continuing a trace**: a `traceparent` header (W3C) from an admin
(session, root token or an admin's API token not limited to projects)
makes the request part of the caller's trace, and its sampled flag keeps
it. Anybody else's `traceparent` is ignored, so nobody can push spans into
another trace or force sampling.

## Who sees what

Admins and users without project limits see every app's trace; only
admins see the control plane's own. A
project-limited user sees only the spans whose `flotila.project` resource
attribute is one of their projects: the control plane builds every query
itself. That attribute comes from the env flotila gives the app, so an app
can send spans claiming another project (it cannot read any); treat the
spans as written by the apps, like their logs.

## Sizing

The store reserves 512 MB of memory and keeps **7 days**, dropping the
oldest days beyond **4 GB** of disk; each collector reserves 128 MB
(memory limited at 100 MB). Change them when installing
(`TRACES_RETENTION=14d TRACES_MAX_DISK_MB=10000 TRACING=true deploy/install.sh`)
or in the component's settings on the Components page. The history is on a
sticky ephemeral disk: it survives job updates and restarts and moves with
the store, but is lost with its node. Busy apps should sample
(`OTEL_TRACES_SAMPLER=parentbased_traceidratio`,
`OTEL_TRACES_SAMPLER_ARG=0.1`).

To use a VictoriaTraces of your own, set `FLOTILA_TRACES=host:port` on the
control plane and point the collector at it.

## API

```
GET /api/traces?project=shop&environment=production&app=web&service=web&name=checkout&errors=true&min_ms=500&range=1h&limit=50
GET /api/traces?…&before=<start of the last trace>     the page before it
GET /api/traces/<trace id>?start=<the trace's start>   its spans (start narrows the search)
GET /api/traces?control_plane=true&errors=true          the control plane's own traces (admins)
GET /api/traces/status                                  {"available": true, "collector": true, "control_plane": {…}}
```

See the [API reference](/reference/api).
