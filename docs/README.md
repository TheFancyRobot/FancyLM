# FancyLM documentation

FancyLM routes requests to local workers and remote peers. Clients keep a
stable model ID while the router starts workers, queues requests and frees
idle capacity. The dashboard and inference API share the same listener.
Examples use the default port 8080. Substitute your published address.

## Start here

1. [Install FancyLM](../README.md#install-fancylm). The standard router
   image contains the dashboard and Docker client. It needs a separate
   inference engine and model files to generate text.
2. [Configure a local model](kb/tutorials/configure-a-local-model.md) or
   [connect a remote peer](kb/guides/connectivity/remote-peers.md). For a
   local model choose a command or let FancyLM plan the worker.
3. Open [Models](http://127.0.0.1:8080/ui/) and run a small request.
   Listing a model only checks discovery. The first inference checks the
   worker image, model mount, capacity and readiness.

Once a tool-capable model is available, open **Help** to ask the Docs agent
about your setup. The same [knowledge base](kb/) is embedded in FancyLM
and available through the [MCP endpoint](kb/guides/api-integration/mcp-endpoint.md).

## Operator guide

| Task | Documentation |
| --- | --- |
| Configure a server | [Overview](kb/guides/configuration/configuration-overview.md), [annotated YAML](config.example.yaml), [JSON Schema](config-schema.json), [macros](kb/guides/configuration/macros.md) |
| Run models | [Worker commands](kb/guides/model-runtime/writing-cmd.md), [automatic placement](kb/guides/routing/gpu-placement.md), [idle unloading](kb/guides/model-runtime/ttl-and-unloading.md) |
| Choose an engine | [Hybrid llama.cpp](kb/guides/routing/gpu-placement.md#run-a-gguf-larger-than-free-vram), [PolyStrata](kb/guides/routing/polystrata.md), [Xolotl](kb/guides/routing/xolotl.md), [DeepSeek and Qwen4 on four V620s](development/v620-3plus1/README.md), [Intel OpenVINO](kb/guides/routing/openvino.md), [per-model overrides](kb/guides/routing/gpu-placement.md#dashboard-model-configuration) |
| Share capacity | [Queues](kb/guides/routing/capacity-and-queues.md), [groups and matrix](kb/guides/routing/groups-and-matrix.md), [profiles and selectors](kb/guides/routing/profiles-and-selectors.md) |
| Connect clients | [Catalog metadata](kb/guides/model-runtime/capabilities-and-model-listings.md), [token pricing](kb/guides/operations/token-pricing.md), [request filters](kb/guides/api-integration/filters-and-request-rewriting.md), [realtime](kb/guides/api-integration/v1-realtime.md), [upstream passthrough](kb/guides/connectivity/upstream-passthrough.md) |
| Operate the dashboard | [Management API](kb/guides/api-integration/dashboard-api.md), [activity and storage](kb/guides/operations/observability-storage-and-activity.md), [performance](kb/guides/operations/performance-monitoring.md), [troubleshooting](kb/guides/model-runtime/troubleshooting-model-wont-load.md) |
| Limit access | [API keys](kb/guides/api-integration/api-keys-and-auth.md), [container permissions](kb/guides/operations/container-security.md), [reverse proxy](kb/guides/connectivity/reverse-proxy-subpath.md), [Tailcat](kb/guides/operations/tailcat.md) |
| Extend a deployment | [Backend guides](kb/guides/upstreams/), [tools and Kubernetes](kb/guides/tools/), [examples](kb/examples/) |

## Development and upgrades

Read the [architecture](development/architecture.md) for the request path,
resource ownership and reload boundaries. See [testing](development/testing.md)
for local, container and physical hardware checks. Follow the
[knowledge base rules](kb/README.md) when changing configuration.

Before upgrading, back up the YAML sources, persistent SQLite store and
any separately mounted model or runtime volumes. Check the
[release notes](../changelog/) and keep the old image and matching data
backup for rollback. After restart, check `/health`, `/v1/models` and
`/api/placement` before running inference.
