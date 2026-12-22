# Continuous profiling

Apps that use a [Pyroscope](https://grafana.com/oss/pyroscope/) SDK or
agent send CPU and memory profiles to the cluster all the time, at a few
percent of overhead: flotila gives every service the address and its name.
The **Profiles** tab of an app shows a service's profiles as a flame graph
over a window (15 minutes to 7 days), per profile type (CPU, allocated
memory, memory in use, goroutines, ... whatever the app sends), and
**Compare** puts the window against the one before it, the same window a
day earlier or a week earlier in one diff graph.

Profiling is optional: install it on the **Components** page (*Continuous
profiling*) or with `PROFILING=true deploy/install.sh`. Until then the
Profiles tab says so, with a link to the Components page for admins.

## How it works

| Part | Job (namespace `flotila-system`) | What it does |
|---|---|---|
| Store | `flotila-profiles`, one instance: [Pyroscope](https://grafana.com/docs/pyroscope/latest/) as a single binary | receives the profiles the apps push, keeps them, merges them into flame graphs; Nomad service `flotila-profiles` |

Pyroscope listens on a static port (4040, the `port` setting) of the
node it runs on, so a restart or an update keeps its address. The apps on
every node push to that address over the cluster's private network; the
host firewall bootstrap.sh installs lets in only that network. It is a
Nomad service, never in the Consul catalog the edge routes from, so no
domain reaches it.

## The env of each service

While the `flotila-profiles` job runs, every deploy sets in each service:

| Variable | Value |
|---|---|
| `PYROSCOPE_SERVER_ADDRESS` | `http://<Pyroscope's node address>:4040` |
| `PYROSCOPE_APPLICATION_NAME` | `<project>--<environment>--<app>--<service>`: the `service_name` label flotila reads the service's profiles by |
| `PYROSCOPE_LABELS` | `flotila_project=…,flotila_environment=…,flotila_app=…,flotila_service=…` |

The app's own env wins: set any of them to send elsewhere. Keep
`PYROSCOPE_APPLICATION_NAME` as flotila sets it, or the Profiles tab will
not find the service's profiles. Apps deployed before profiling was
installed get the env with their next deploy (a rollout of all apps does it
at once). If Pyroscope moves to another node (its node is lost or drained),
redeploy the apps to give them the new address.

The env does nothing by itself: the app needs a Pyroscope SDK or agent.

- Java: the [Java agent](https://grafana.com/docs/pyroscope/latest/configure-client/language-sdks/java/)
  (`JAVA_TOOL_OPTIONS=-javaagent:/pyroscope/pyroscope.jar`) reads all three.
- .NET: the [.NET profiler](https://grafana.com/docs/pyroscope/latest/configure-client/language-sdks/dotnet/)
  also needs `PYROSCOPE_PROFILING_ENABLED=1`.
- Node.js: `@pyroscope/nodejs` reads the address and the name.
- Go, Python, Ruby: pass them to the SDK, e.g. in Go:

```go
pyroscope.Start(pyroscope.Config{
	ApplicationName: os.Getenv("PYROSCOPE_APPLICATION_NAME"),
	ServerAddress:   os.Getenv("PYROSCOPE_SERVER_ADDRESS"),
	ProfileTypes:    []pyroscope.ProfileType{pyroscope.ProfileCPU, pyroscope.ProfileAllocSpace, pyroscope.ProfileInuseSpace},
})
```

## Reading a flame graph

The root (*total*) is on top, the functions it called below it; a frame is
as wide as its share of the samples (its *total*: itself and everything it
called), and *self* is the part spent in the function itself. Colours follow
the package, so a package's functions look alike.

- **Hover** a frame for its function, self and total (with their share).
- **Click** a frame to zoom into it: it fills the width, its ancestors stay
  on top dimmed. **Reset zoom** or **Escape** goes back.
- **Highlight functions** greys out every frame that does not match the
  text and tells what share of the samples the matching ones hold.
- The **keyboard**: focus the graph, then the arrow keys move up to the
  caller, down to the biggest callee and sideways; Enter zooms. The focused
  frame is read out with its self and total.
- **Functions** below the graph lists every function by self, with its
  total (a function that calls itself counted once); click one to highlight
  it in the graph.

In **Compare**, a frame is as wide as both windows together and coloured by
how its share of the samples changed: red when it takes more in the
comparison (the newer window), green when less, grey when about the same
(full colour at 5 percentage points or more). The tooltip and the
Functions table give the numbers of both windows.

## Who sees what

The Profiles tab and the API read Pyroscope only through the control
plane, under the app: a user needs the viewer role in the app's project
(an API token the `logs` scope). The control plane builds every query
itself from the app's ID and one of its services
(`{service_name="<app id>--<service>"}`); nothing of the request goes into
the query but the profile type, checked against Pyroscope's type format.
Answers are limited to 32 MB and 30 seconds.

Pyroscope has no sign-in of its own, so any workload in the cluster can
reach its port, like central logs and tracing: an app can push profiles
under another app's name, and a container could read Pyroscope's API
directly. Profiles hold function names and stack shapes, not data; treat
them as written by the apps.

## Sizing

Pyroscope reserves 768 MB of memory and keeps **7 days** (`retention`).
Change it when installing (`PROFILES_RETENTION=14d PROFILING=true
deploy/install.sh`) or in the component's settings on the Components page.
The history is on a sticky ephemeral disk (`max_disk_mb`, 4000): it
survives job updates and restarts and moves with the store, but is lost
with its node.

To query a Pyroscope of your own, set `FLOTILA_PROFILES=host:port` on the
control plane; deploys set the env only while the `flotila-profiles` job
runs, so point the apps at it with their own env.

## API

```
GET /api/profiles/status                                     {"available": true, "env": true}
GET /api/apps/<id>/profiles/types?service=web&range=1h       the profile types the service sent
GET /api/apps/<id>/profiles?service=web&type=<type id>&range=1h
GET /api/apps/<id>/profiles?service=web&type=<type id>&from=<RFC 3339>&to=<RFC 3339>&max_nodes=8192
GET /api/apps/<id>/profiles/diff?service=web&type=<type id>&left_from=…&left_to=…&right_from=…&right_to=…
```

See the [API reference](/reference/api).
