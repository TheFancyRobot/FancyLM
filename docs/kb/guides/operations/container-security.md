---
title: Container security
summary: Set permissions for the engine-free router and its separate model servers.
category: guides
tags: [containers, docker, podman, security, non-root]
config_keys: []
updated: 2026-12-14
---

# Container security

The default FancyLM image runs as the non-root `app` user (UID and GID
10001). Mount the config read-only at `/etc/fancylm/config/config.yaml`.
If you configure a persistent store, give that user write access to its
directory. An unreadable config prevents startup.

The router can reach a model server over HTTP. Give GPU device access and
model volumes to the engine container that uses them.

## Docker management

The Compose router uses the host Docker socket to inspect images, run
placement probes and launch sibling workers. Access to that socket grants
broad control of the host even to a non-root process. Bind the dashboard
to a trusted interface. Use authenticated access and TLS for remote use.
Mount models read-only and keep credentials out of saved model YAML.

Set `FANCYLM_MODEL_EDITOR_KEY` in the router environment to restrict
engine setup and unlock advanced model YAML. Without a key, advanced
edits and image tag removal are disabled, but other setup actions may
still be available. The key does not replace API authentication. See
[management endpoints](../api-integration/dashboard-api.md).

When a root container is unavoidable, Docker's [user namespace
remapping](https://docs.docker.com/engine/security/userns-remap/) can map the
container user to an unprivileged host user. Podman supports equivalent
per-container UID/GID mappings through [user
namespaces](https://docs.podman.io/en/latest/markdown/podman-run.1.html#set-uid-gid-mapping-in-a-new-user-namespace).

Treat model files and surrounding tooling as part of the security boundary.
The LLM ecosystem has had [unsafe model serialization
issues](https://huggingface.co/docs/hub/security-pickle); non-root images reduce
the impact of an unknown vulnerability but do not replace careful image,
mount, and permission review.
