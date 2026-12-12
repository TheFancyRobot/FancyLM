---
title: Rewriting requests with filters
summary: Rewrite request parameters, set alias-specific values, and ban tokens while preserving other client token biases.
category: guides
tags: [filters, strip-params, set-params, set-if-undefined, aliases, sampling]
config_keys: [models.*.filters, models.*.filters.stripParams, models.*.filters.setParams, models.*.filters.setParamsByID, suppressThinkingTags, models.*.suppressThinkingTags, models.*.filters.banTokensWhenThinkingOff, peers.*.filters, peers.*.filters.banTokensWhenThinkingOff]
updated: 2026-12-07
---

# Rewriting requests with filters

Filters modify the JSON request body before it reaches the upstream server.
Models and peers support `stripParams`, `setParams` and `banTokensWhenThinkingOff`.
Local models also support `setParamsByID`.

The request's `model` parameter is protected: `stripParams` cannot remove it,
and `setParams` cannot override it.

## `stripParams` — remove parameters

A comma-separated list of JSON keys to delete from the request body:

```yaml
models:
  qwen-coder:
    filters:
      stripParams: "temperature, top_p, top_k"
```

Use it when the model has been tuned with specific sampling settings in `cmd`
and you don't want clients overriding them, or when a peer rejects parameters
it doesn't understand.

The `model` parameter can never be stripped. Stick to sampling parameters —
stripping structural fields will break requests.

## `setParams` — force values

```yaml
models:
  qwen-coder:
    filters:
      setParams:
        temperature: 0.7
        top_p: 0.9
```

Runs on every request to the model and overrides whatever the client sent.
Values may be strings, numbers, booleans, arrays or objects. `model` and other
protected params cannot be overridden.

A key ending in `?` is **set-if-undefined** instead: it applies only when the
body does not already carry that parameter, so a client that sends its own
value wins. Works in `setParams` and `setParamsByID` alike — see
`guides/api-integration/set-if-undefined`.

```yaml
      setParams:
        temperature: 0.7    # forced
        max_tokens?: 4096   # only if the request didn't set max_tokens
```

For peers this is how you inject provider-specific settings:

```yaml
peers:
  openrouter:
    proxy: https://openrouter.ai/api
    apiKey: ${env.OPENROUTER_API_KEY}
    models: [z-ai/glm-4.7]
    filters:
      setParams:
        provider:
          data_collection: "deny"
          zdr: true
```

## `setParamsByID` — variants without reloading

This is the interesting one. It maps a model ID to a set of parameters, and
**automatically creates a model alias for each key**. One loaded model then
serves several API-visible variants:

```yaml
models:
  gpt-oss-120b:
    filters:
      setParamsByID:
        "${MODEL_ID}":
          chat_template_kwargs: { reasoning_effort: medium }
        "${MODEL_ID}:high":
          chat_template_kwargs: { reasoning_effort: high }
        "${MODEL_ID}:low":
          chat_template_kwargs: { reasoning_effort: low }
```

Clients can now request `gpt-oss-120b`, `gpt-oss-120b:high` or
`gpt-oss-120b:low`. All three hit the same running process — no swap, no
reload — with different parameters applied.

`setParamsByID` runs **after** `setParams`, so it wins on any key they share.

## Suppress stray thinking tags

Some checkpoints generate a fresh `<think>` token after their chat template
has already closed an empty thinking block. On llama.cpp, FancyLM can block
sampling that opening token while leaving the chat template and other client
biases intact.

### Set the default and model overrides

```yaml
suppressThinkingTags: true
models:
  qwen:
    cmd: llama-server --port ${PORT} --model /models/qwen.gguf
    filters:
      banTokensWhenThinkingOff: [248068]
  ling:
    cmd: llama-server --port ${PORT} --model /models/ling.gguf
    suppressThinkingTags: false
    filters:
      banTokensWhenThinkingOff: [156903]
```

Replace the paths and IDs with those for your checkpoints. The server default
is on for models that explicitly list IDs under
`filters.banTokensWhenThinkingOff`. Omit the model's `suppressThinkingTags` to
inherit the global setting, or set it to `true` or `false` to override it.

In the dashboard, open **Settings → Inference** for the global default, or
open a model's gear menu and use **Suppress stray thinking tags**. Saves
apply to subsequent requests without restarting a model. The dashboard stores
its overrides alongside model labels and idle timeouts. Select **Use
configured setting** to clear the dashboard override.

FancyLM checks these sources in order and uses the first value it finds.

1. Model dashboard override
2. Model YAML value
3. Global dashboard override
4. Global YAML value or the server default

For a peer with verified `filters.banTokensWhenThinkingOff` IDs, the global
setting applies. Set peer IDs only if every model served by that peer uses
those IDs for the same purpose.

### Check a checkpoint before configuring it

| Models or template | Scope |
| --- | --- |
| Qwen3.5 and Qwen3.6-style templates | Explicit thinking-off prefills an empty `<think>` block. Several locally inspected Qwen3.6, Qwen3.8, and Qwen4 GGUFs use opening token `248068`. The DavidAU Qwen3.8-40B Q6_K checkpoint reproduced the extra tag in generation and responded to the ban. [Qwen3.5 template](https://huggingface.co/Qwen/Qwen3.5-35B-A3B/blob/main/chat_template.jinja), [Qwen3.6 template](https://huggingface.co/Qwen/Qwen3.6-35B-A3B/blob/main/chat_template.jinja) |
| Ling 3.2 Air | The template also prefills an empty block. Three locally inspected Ling 3.2 GGUFs use opening token `156903`. Verify the effect on your checkpoint independently of any general repetition or looping. [Ling template](https://huggingface.co/inclusionAI/Ling-3.2-air/blob/main/chat_template.jinja) |
| Gemma 4 | The template opens a thought channel with `<\|channel>thought`. Banning a shared channel marker could affect generation outside the thought channel. [Gemma 4 template](https://huggingface.co/google/gemma-4-31B-it/blob/main/chat_template.jinja) |
| GPT-OSS and reasoning-only templates | GPT-OSS uses Harmony channels and `reasoning_effort`. The original DeepSeek-R1 template inserts an open thinking block without this boolean switch. Those templates need their own reasoning controls. [GPT-OSS template](https://huggingface.co/openai/gpt-oss-20b/blob/main/chat_template.jinja), [DeepSeek-R1 template](https://huggingface.co/deepseek-ai/DeepSeek-R1/blob/main/tokenizer_config.json) |

1. Use llama.cpp's `/apply-template` with a normal chat request and
   `"chat_template_kwargs":{"enable_thinking":false}`. Check that the generation
   prompt has already closed the empty block. Compare with thinking enabled.
2. Query the running model's `/tokenize` endpoint to get the opening tag's ID.
   Use a single token whose piece is the whole opening tag. A list of fragments
   would ban those fragments anywhere in a reply.

   ```sh
   curl -fsS http://127.0.0.1:8080/upstream/qwen/tokenize \
     -H 'Content-Type: application/json' \
     -d '{"content":"<think>","add_special":false,"parse_special":true,"with_pieces":true}'
   ```

3. Compare `/v1/chat/completions` with the setting off and on, using the same
   prompt and seed. Confirm that thinking enabled still works. [llama.cpp server endpoints](https://github.com/ggml-org/llama.cpp/blob/master/tools/server/README.md)

The filter adds llama.cpp's `false` bias only when the request's effective
`chat_template_kwargs.enable_thinking` is Boolean `false`. It keeps biases
for other tokens in a `logit_bias` object or in llama.cpp's list of token-bias
pairs. A `logit_bias?` default would be skipped when the client supplies a
bias, while a forced `logit_bias` would replace all entries. If a client
leaves thinking to the upstream default, the filter leaves its biases as
supplied. The workaround targets the configured opening token and cannot
prevent unrelated loops or erase reasoning already in the prompt.

## Order of operations

1. Profile pins resolve the requested ID
2. Aliases resolve
3. `stripParams` removes keys
4. `setParams` applies
5. `setParamsByID` applies, overriding `setParams`
6. `banTokensWhenThinkingOff` applies to the resulting `logit_bias` if thinking is off
7. The request is proxied

Filters apply in sequence. A
set-if-undefined key (`key?`) checks the body at its own stage, so a stripped
key counts as undefined and a key an earlier stage set counts as defined.

## When not to use filters

If you want a genuinely different configuration — different context size,
different GPU layers — that is a separate model entry, not a filter. Filters
only rewrite the request body; they cannot change how the server was started.

## Related

- `guides/api-integration/set-if-undefined` — set a parameter only if the request didn't
- `reference/config/models` — the annotated `filters` block
- `reference/config/peers` — peer filters
