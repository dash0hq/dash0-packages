<!-- Generated from docs/features.yaml by `make features`. Edit that file, not this one. -->

# Features by language

The tables show what each language package does with its shipped `otel-config.yaml` in effect and no `OTEL_CONFIG_FILE` set.
Some features come from that file, and others from the Dash0 distribution or the upstream SDK, so editing the file does not turn every row off.
Each language page says which settings its file keeps or replaces: [.NET](../packaging/common/dotnet/README.md), [Java](../packaging/common/java/README.md), [Node.js](../packaging/common/nodejs/README.md), [Python](../packaging/common/python/README.md) and [Ruby](../packaging/common/ruby/README.md).

In the tables, ✓ means yes, — means no, and ? means not verified yet.

### Trace sampling

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Default sampler | `parent_based(always_on)` | `always_on` ¹ | `parent_based(always_on)` | `always_on` ² | `parent_based(always_on)` |
| Records spans when the incoming parent is not sampled | — | ✓ | — | ✓ | — |

- ¹ Java, Default sampler: The distribution also writes `always_on` into a configuration file that names no sampler, so removing it from the file changes nothing.
- ² Python, Default sampler: Only the file sets it, so a file that names no sampler gets `parent_based(always_on)`.

### Propagation

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| W3C `tracecontext` and `baggage` | ✓ | ✓ | ✓ | ✓ | ✓ |
| AWS X-Ray (`xray`) | ✓ | ✓ | ✓ | ✓ | ✓ |

### Resource attributes

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Host (`host.*`) | ✓ | ✓ | ✓ | — ¹ | — ² |
| Process (`process.*`) | ✓ | ✓ | ✓ | — ³ | ✓ ⁴ |
| Container (`container.id`) | ✓ | ✓ | — ⁵ | — | ✓ |
| Kubernetes pod (`k8s.pod.uid`) | — | — | ✓ | ✓ | ✓ |
| `service.name` when none is set | Entry assembly name | Spring application name, jar manifest `Implementation-Title`, or jar file name ⁶ | `name` in the nearest `package.json` | Installed package, `pyproject.toml` or script name | Rails or Rack application, or script name |
| Distribution (`telemetry.distro.*`) | ✓ | ✓ | ✓ | ✓ | ✓ |
| Package (`dash0.package.*`) | ✓ | ✓ | ✓ | ✓ | ✓ |

- ¹ Python, Host (`host.*`): The Python distribution does not add host attributes without a configuration file either, so the file leaves the detector out to keep the resource the same; add `host` to the file to get them.
- ² Ruby, Host (`host.*`): The Ruby SDK has no host detector.
- ³ Python, Process (`process.*`): The Python distribution does not add process attributes without a configuration file either, so the file leaves the detector out to keep the resource the same; add `process` to the file to get them.
- ⁴ Ruby, Process (`process.*`): The Ruby SDK adds process attributes to every resource, so there is no detector to list.
- ⁵ Node.js, Container (`container.id`): The Node.js SDK cannot build its container detector from a configuration file.
- ⁶ Java, `service.name` when none is set: The first of these that is set wins, from the `spring`, `manifest` and `jar` detectors the file lists; a `java -cp` launch with no Spring application name gets `unknown_service:java`.

### Export

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Traces, metrics and logs over OTLP/HTTP | ✓ | ✓ | ✓ | ✓ | ✓ |
| `OTEL_METRIC_EXPORT_INTERVAL` and `OTEL_METRIC_EXPORT_TIMEOUT` | ✓ | ✓ ¹ | ✓ | ✓ | — |

- ¹ Java, `OTEL_METRIC_EXPORT_INTERVAL` and `OTEL_METRIC_EXPORT_TIMEOUT`: Write them in milliseconds, without a unit; a value such as `30s` makes the agent reject the whole file, and the JVM then runs without instrumentation.

### Control

| Feature | .NET | Java | Node.js | Python | Ruby |
| --- | --- | --- | --- | --- | --- |
| Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE` | ✓ ¹ | ✓ | ✓ ² | ✓ | ✓ |
| `DASH0_DISABLE=true` turns instrumentation off | ✓ | ✓ | ✓ | ✓ | ✓ |
| `DASH0_AUTOMATIC_SERVICE_NAME=false` turns the derived `service.name` off | — ³ | — | ✓ | ✓ | ✓ |

- ¹ .NET, Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE`: Unless `OTEL_EXPERIMENTAL_FILE_BASED_CONFIGURATION_ENABLED` is set to anything other than `true`.
- ² Node.js, Reads `/etc/opentelemetry/<language>/otel-config.yaml` without `OTEL_CONFIG_FILE`: On Node.js 18.19.0 or later, except 20.0.0 to 20.5.1; older versions ignore the file and configure themselves from the environment, so the tables do not apply to them.
- ³ .NET, `DASH0_AUTOMATIC_SERVICE_NAME=false` turns the derived `service.name` off: The SDK's own fallback still names the service after the entry assembly, so the flag only drops `service.version`.
