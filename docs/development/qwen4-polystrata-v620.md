# Qwen4-35B-A3B slots on one V620

For the 128K single-slot Qwen4 profile alongside 256K DeepSeek, see the
[3+1 guide and benchmark](v620-3plus1/README.md). The earlier comparison
below used shorter windows to evaluate slot counts.

Measured December 15, 2026 on Radeon Pro V620 PCI device `83:00.0`
(30,704 MiB reported by AMD sysfs). The model was Unsloth UD-Q4_K_XL with
the separate Q8_0 PLE table, using PolyStrata frontend `2bf0c4a` and the
local HIP `strata-poly` build.

Both arms used one engine, 65,536 tokens per slot, resident Q8_0 KV,
drafting disabled, eight CPU threads, and a 4,096 MiB VRAM reserve.
Clients submitted distinct prompts together. The baseline prompts
contained 1,010 synthetic operations records and requested a shift
handoff with up to 160 generated tokens. Recall prompts used independent
ledgers and asked for the exact incident code with no surrounding text.
Depth is the insertion point by record count. Each slot count was
measured in one run.

| Metric | Two slots | Three slots |
|---|---:|---:|
| Handoff input tokens per request | 42,481–42,668 | 42,481–42,668 |
| Handoff first-token time | 20.0–44.2 s | 20.4–71.1 s |
| Handoff batch wall time | 47.3 s | 74.1 s |
| Handoff output, including prefill | 6.76 tok/s | 6.48 tok/s |
| Peak card VRAM | 26,610 MiB | 26,600 MiB |
| Exact recall, 42,621–42,698 input tokens | 2/2 at 10% and 52% | 3/3 at 10%, 52%, and 89% |

The third slot increased concurrency but lowered aggregate throughput and
increased worst request latency in this run. The engine prefills long
prompts in turn, so prefill dominated the short decode periods. The
third slot left room for 9,606 of 10,240 experts on the GPU, compared with
10,020 with two slots. The two configurations used almost the same VRAM.

A separate run through FancyLM verified that the managed worker reported
two slots and returned both exact codes for concurrent 42,663- and
42,698-token prompts, at ledger depths of 52% and 89%.
