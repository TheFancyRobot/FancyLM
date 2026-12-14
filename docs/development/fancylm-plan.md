# Original FancyLM implementation plan

This document records the initial targets for the fork. For current behavior see the [architecture](architecture.md) and [operator documentation](../README.md). The original finite-timeout goal changed. A timeout of zero disables idle unloading.

Start from the MIT-licensed llama-swap v279 release. Keep its request proxy, process supervision, groups, profiles, and OpenAI-compatible routes as the base. Develop and test the fork alongside the installed instance.

| Milestone | Acceptance criterion |
| --- | --- |
| Parallel instance | The test router binds to 127.0.0.1:8011, assigns its own worker ports and uses its own database. CPU simulation exercises the lifecycle. |
| GPU placement | A request discovers available memory, estimates the selected backend's requirements and starts one worker. Try one card first, then supported multi-card layouts. Account for other workloads and serialize competing cold starts. |
| Memory pressure | Try free capacity first. Only idle workers owned by this router are candidates for reclamation. Recheck telemetry after reclamation and load. Bound the placement wait and cancel abandoned requests. |
| Idle lifetime | Every local model has a finite timeout. Protect active requests and streams, start the idle clock after the last request, and apply durable per-model overrides immediately. |
| Models UI | Show per-card free and total VRAM, assignments, estimated per-model allocations, queue reason, and idle countdown. Allow editing and resetting the timeout. |
| Engine qualification | Exercise simulated admission and launch contracts first. Verify estimates against observed per-card consumption and successful inference on dedicated hardware for each backend and model format before claiming hardware qualification. |

The engine-specific adapter produces launch arguments, environment and a per-device estimate. Future engines implement that contract. The scheduler owns admission, readiness, idle eviction and cancellation. Real-device qualification is a separate testing step requiring an available GPU host.
