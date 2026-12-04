---
title: Startup preloading and hooks
summary: Load selected models at startup and run hooks around lifecycle events.
category: guides
tags: [startup, preload, hooks, operations]
config_keys: [hooks, models.*.ttl]
updated: 2026-08-28
---

# Startup preloading and hooks

Use startup hooks when an external action must run as llama-swap starts, and
choose models that fit in available memory. A preloaded model also follows its
idle timeout, starting from readiness.

Keep hook commands fast and observable. A failing hook or a model that cannot
become healthy should be diagnosed in logs before adding retries.
