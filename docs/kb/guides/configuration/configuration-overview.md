---
title: Configuration overview
summary: Start with one small config.yaml, get the Docs agent running, then grow into config.example.yaml as you need more.
category: guides
tags: [getting-started, configuration, minimal, docs-agent, cmd]
config_keys: [models.*.cmd, models.*.placement, models.*.capabilities, store.path]
updated: 2026-12-14
---

# Configuration overview

Start with `-config config.yaml`. Use `-config-dir` to add YAML fragments.
The dashboard can also save scanned directories, per-model overrides and
engine choices in the store. Keep the SQLite data directory persistent.
Saving an override leaves the source YAML intact.

Choose one launch mode per local model. Use `cmd` for a foreground process
or `placement` for a managed worker. A peer can serve an existing remote
endpoint. See [automatic placement](../routing/gpu-placement.md) for engine
selection, context, hybrid inference and memory requirements.

## Start smaller than you think

Nothing requires a full configuration before FancyLM will run. The most
useful first step is getting one model running well enough to ask the Help
page's Docs agent about everything else, instead of reading it all here.

This example uses [a worker command](../model-runtime/writing-cmd.md). It is a minimal
config for gemma-4-12B, the model the Docs agent is evaluated against, in
[Q4_K_M](https://huggingface.co/unsloth/gemma-4-12b-it-GGUF). If you have a
smaller GPU or none at all, use the lighter
[gemma-4-E4B](https://huggingface.co/unsloth/gemma-4-E4B-it-GGUF) instead —
same config, just point `--model` at that GGUF.

```yaml
models:
  gemma-4-12B:
    cmd: |
      llama-server --port ${PORT}
      --model /path/to/gemma-4-12b-it-Q4_K_M.gguf
    capabilities:
      tools: true
```

Recent llama-server builds enable `--jinja` (needed for tool calling) by
default. If the model describes a tool call in prose instead of making one,
your build is older than that — add `--jinja` to `cmd` explicitly. See
`guides/model-runtime/writing-cmd` and
`guides/model-runtime/capabilities-and-model-listings` for more on
`capabilities.tools: true`, which only advertises support in `/v1/models`
and doesn't enable it by itself.

Start FancyLM and open http://localhost:8080:

```bash
fancylm -config config.yaml -listen localhost:8080
```

`-validate` checks a config file and exits without starting anything, which
is useful while you're still getting the YAML right:

```bash
fancylm -config config.yaml -validate
```

## Ask, don't grep

Once a model is running, open **Help** in the sidebar, pick a tool-capable
model, and ask it directly — how do I add a second model, what does `ttl`
do, why won't my model load. It reads the same knowledge base and
`config.example.yaml` that back these articles, so its answers point at the
same real settings instead of guessing.

## When you need everything

[`config.example.yaml`](../../../config.example.yaml) documents every setting
FancyLM has, each with its own comment. It's long and covers advanced
cases most configs never touch — treat it as a reference to search, not
something to read top to bottom.

## Related

- `guides/model-runtime/writing-cmd` — the full `cmd` and `proxy` picture
- `guides/model-runtime/capabilities-and-model-listings` — what `capabilities` does and doesn't do
- `guides/model-runtime/troubleshooting-model-wont-load` — when a model won't start
- `reference/config/*` — every setting in `config.example.yaml`, searchable by section

## Applying changes

Use `-watch-config` to follow file changes or send SIGHUP on supported
systems. Admitted inference, including queued and streamed work, can
delay a reload. New inference waits behind it. Check Activity for long
sessions before changing the catalog. A failed validation leaves the
previous configuration running.

Saving model launch overrides through the dashboard requires all local
workers to be unloaded. A busy catalog returns a conflict. Changing a label
or engine preference uses the [settings API](../api-integration/dashboard-api.md)
and does not restart a running worker.
