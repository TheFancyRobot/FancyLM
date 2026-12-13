---
title: Container security
summary: Set permissions for the engine-free router and its separate model servers.
category: guides
tags: [containers, docker, podman, security, non-root]
config_keys: []
updated: 2026-08-29
---

# Container security

The default FancyLM image runs as the non-root `app` user (UID and GID
10001). Mount the config read-only at `/etc/fancylm/config/config.yaml`.
If you configure a persistent store, give that user write access to its
directory. An unreadable config prevents startup.

The router can reach a model server over HTTP. Give GPU device access and
model volumes to the engine container that uses them.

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
