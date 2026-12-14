# Qwen3.8 Flash Next on three Radeon Pro V620 cards

Measured on December 14, 2026 with a 24-core EPYC 7402P and 94 GiB of RAM.
Each tested card reported 30,704 MiB. A separate service used the fourth
card throughout. These results describe this host and this model.

| Configuration | First text (s) | Decode (tokens/s) | Reply (s) | Long first text (s) | Long reply (s) | VRAM (GiB) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| llama.cpp, 12 CPU expert layers | 1.35 | 18.2 | 8.24 | 11.89 | 18.76 | 60.7 |
| llama.cpp, GPU experts | 0.37 | 34.6 | 4.04 | 1.72 | 5.59 | 78.2 |
| PolyStrata, lookup drafting | 0.60 | 36.8 | 4.05 | 2.42 | 5.86 | 78.7 |
| PolyStrata, MTP | 0.57 | 60.2 | 2.69 | 2.47 | 4.70 | 79.8 |

The first three columns of measurements are medians over three short prompts
(34–37 tokens). The longer prompt was a single 1,123-token weather report task.
Every reply reached the 128-token cap. VRAM is the largest sum of the three
cards' sysfs readings immediately after a measured request. Startup and
transient peaks are excluded.

## Setup

- Both servers read the same four Unsloth UD-Q4_K_XL shards (103.7 GiB).
  [PolyStrata's packer](https://github.com/simplexai-labs/PolyStrata/blob/2bf0c4a90f829727d0f82d5ff5cb367d9da3ec96/docs/UNSLOTH_Q4.md)
  converted 195 projections to BF16 for compatibility.
- FancyLM routed to llama.cpp ROCm b13186 with a 512-token batch, 128-token
  microbatch, flash attention and 20 CPU threads. The GPU control removed
  only `LLAMA_ARG_N_CPU_MOE=12` from the hybrid profile.
- PolyStrata commit `2bf0c4a` served the
  [Strata 0.1.73 RX 6000 engine](https://github.com/Niko1221/Strata/releases/tag/v0.2.25)
  directly. The 0.1.79 binary bundled in the q4-lite archive rejected the expert
  layout. Automatic placement split 48 layers evenly and cached all experts.
  Both runs used a 40 GiB resident budget, a four-token verification window
  and `STRATA_ROUTE_TAIL_SKIP=0`. The second added a Q2_0 multi-token
  prediction (MTP) draft head with `--spec-min-p 0.5`.

## Method and limits

One client streamed chat completions over loopback, one at a time, with
16,384 context tokens, temperature zero and thinking disabled. A separate
arithmetic warm-up returned 42 on each run. First text measures the delay
from sending the request to receiving visible content. Decode is 127 divided
by seconds from first to last text chunk, an approximation when tokens arrive
in groups. Reply time includes prompt processing and the complete stream.

For each of “The water cycle”, “Photosynthesis” and “The phases of the moon”,
the prompt appended “: write a detailed science lesson of at least 300 words
for beginners. Include examples.” The longer request asked for a detailed
300-word trend report from 50 daily rain and temperature observations.

The two PolyStrata runs produced identical text across all five requests.
MTP accepted 295 of 485 proposals across the four timed requests. Outputs
differed between engines. This small sample measures serving performance,
not accuracy or long-context stability. The hybrid baseline deliberately
trades speed for lower GPU use. Host load and file cache state varied.
Draft preparation ran in the background during the first two configurations.

## Adaptive MTP placement through FancyLM on port 8011

On December 14, 2026 the same Qwen3.8 Flash Next UD-Q4_K_XL model ran first
on two V620s and then on three through the main router. The three-card run
finished faster on all eight paired requests. Total warm request time fell
from 33.91 to 27.73 seconds (18.2%). The third card traded an additional
24.2 GiB of GPU memory for 20.35 GiB less page-locked expert memory in RAM.

| Measurement | Two GPUs | Three GPUs |
| --- | ---: | ---: |
| Median decode rate, all prompts (tokens/s) | 46.25 | 55.45 |
| Short prompt median first text (s) | 0.68 | 0.62 |
| Short prompt median reply (s) | 3.41 | 2.89 |
| Longer prompt median first text (s) | 2.82 | 2.01 |
| Longer prompt median reply (s) | 5.74 | 4.54 |
| Draft tokens accepted | 558/1,001 | 561/995 |
| Median aggregate GPU memory after reply (GiB) | 55.45 | 79.68 |
| Page-locked expert memory (GiB) | 30.88 | 10.53 |

FancyLM selected HIP devices 1 and 0 with two other models resident. After
the timed run, PolyStrata was unloaded. A request reclaimed the first card
freed from an idle worker. Once a different idle worker unloaded, the same
model ID started on devices 3, 0 and 2. The remaining card was occupied.
The worker logs confirmed the 24/24 and 16/16/16 layer splits, with the
Q2_0 MTP draft head in both. Placement before and after every timed request
matched the expected cards. The configuration stayed at a minimum of two
and maximum of three GPUs, 29,000 MiB per card plus 1,024 MiB headroom.
The worker used a 2,304 MiB internal VRAM reserve in both runs.

Each run used five short science prompts (34–37 tokens), three weather
prompts (1,121–1,123 tokens), temperature zero, thinking disabled, a 16K
context and one streaming request at a time. All returned 128 tokens with
zero cached prompt tokens. Decode rates here use the server's reported
timings. First text and full reply times were measured by the client.
The two-card worker was already warm. The three-card cold request took
191 seconds including loading and was excluded, as were arithmetic checks.
Other clients were active and a model queued during the three-card run.
Generated text differed on five pairs. This is one pass on a shared host.

## Single V620 with MTP

Both single-card passes used HIP device 2 (`0000:43:00.0`) through a
temporary loopback router on port 18093 with the same FancyLM image as
8011. The first used the production profile with placement fixed to one
card. The second raised only `--resident-budget-gib` from 40 to 52.
The two- and three-card columns reuse the 8011 runs above. All four
passes used identical requests, zero cached prompt tokens and 128 output
tokens per timed reply. The Q2_0 draft head loaded on both single-card
starts and all timed requests reported speculative drafts.

| Metric | 1 GPU, 40 GiB | 1 GPU, 52 GiB | 2 GPUs, 40 GiB | 3 GPUs, 40 GiB |
|---|---:|---:|---:|---:|
| Median decode (tokens/s) | 26.40 | 32.30 | 46.25 | 55.45 |
| Short median first text (s) | 0.95 | 0.80 | 0.68 | 0.62 |
| Short median reply (s) | 5.89 | 5.03 | 3.41 | 2.89 |
| Longer median first text (s) | 5.31 | 3.52 | 2.82 | 2.01 |
| Longer median reply (s) | 8.98 | 7.13 | 5.74 | 4.54 |
| Sum of eight reply times (s) | 74.51 | 85.74 | 33.91 | 27.73 |
| Draft tokens accepted | 551/1,009 | 552/962 | 558/1,001 | 561/995 |
| Median aggregate GPU memory (GiB) | 27.79 | 27.81 | 55.45 | 79.68 |
| Page-locked expert memory (GiB) | 40.00 | 52.00 | 30.88 | 10.53 |

The single-card cold requests took 123 and 149 seconds and are excluded.
The GPU cached 20.64 GiB of experts, leaving 51.09 GiB outside VRAM.
At 40 GiB the engine reported 21,495 cumulative expert file reads by
the last reply. At 52 GiB it reported 33. The first longer prompt still
took 20.14 and 17.77 seconds respectively to show text.

The 52 GiB run includes a 30.43-second short reply at 4.3 tokens/s.
Another worker started on a separate card during that pass and host swap
usage rose. The cause of the stall is unclear. Treat one card as a
capacity fallback. The higher RAM budget improved median speed by 22%
but did not improve total time in this single shared-host trial.

## Four V620s with MTP on port 8011

On 2026-12-14, with the other clients paused, FancyLM selected HIP
devices 3, 2, 1 and 0 automatically under the deployed one-to-four GPU
policy. The worker confirmed layers 0–11, 12–23, 24–35 and 36–47. Each
card held 6,144 expert slots. The 830 MiB Q2_0 MTP head loaded and
the worker reported zero expert blobs read from disk during generation.
The 40 GiB expert RAM budget remained in effect. Zero resident expert
memory refers only to the expert tier, not overall process RAM.

The cold request took 165.34 seconds. It and the arithmetic check are
excluded. The eight timed requests matched the earlier passes exactly,
including input token counts. All returned 128 tokens with no prompt
cache reuse. All four cards were assigned before and after each reply.
Six replies matched the three-card output exactly.

| V620s | Median decode (tokens/s) | Median first text, short / long (s) | Median reply, short / long (s) | Eight replies (s) | Median total VRAM (GiB) | Resident experts in RAM (GiB) | Drafts accepted |
|---|---:|---:|---:|---:|---:|---:|---:|
| 1 | 26.40 | 0.95 / 5.31 | 5.89 / 8.98 | 74.51 | 27.79 | 40.00 | 551/1,009 |
| 1, tuned | 32.30 | 0.80 / 3.52 | 5.03 / 7.13 | 85.74 | 27.81 | 52.00 | 552/962 |
| 2 | 46.25 | 0.68 / 2.82 | 3.41 / 5.74 | 33.91 | 55.45 | 30.88 | 558/1,001 |
| 3 | 55.45 | 0.62 / 2.01 | 2.89 / 4.54 | 27.73 | 79.68 | 10.53 | 561/995 |
| 4 | 56.40 | 0.54 / 1.79 | 2.71 / 4.28 | 29.12 | 93.91 | 0.00 | 566/979 |

Four cards finished seven of eight replies faster than three. The first
timed reply took 5.59 seconds versus 2.90 seconds, enough to reverse the
total. The 1.7% median decode gain is small relative to the variation
in these single passes. The two- and three-card runs shared the host with
other active clients. The single-card runs used the loopback router.

## GLM-5.3-Flash GSQ-RCO 3.0-bit on four V620s

The December 14, 2026 trial used the same [113.59 GB Q4_K-attention GGUF](https://huggingface.co/neuralll/GLM-5.3-Flash-GSQ-RCO-3.0bit-Q4Kattn-GGUF/tree/7feedfeb5ee924bfbe0064c63b124728b443ddc0)
in both engines. The GGUF omits NextN. [PolyStrata](https://github.com/simplexai-labs/PolyStrata/blob/2bf0c4a90f829727d0f82d5ff5cb367d9da3ec96/docs/GLM.md)
used a separate 2.79 GB draft block extracted from Unsloth UD-IQ2_XXS
revision `621d456e93e926e4b52f85cff5f634358c1828f9`. Both SHA-256 checks passed.
The installed llama.cpp ROCm server (b13186, d3178706c) ran standard decoding.
This compares two serving configurations. Measuring the benefit of MTP
alone would require an additional PolyStrata run with drafting disabled.

| Metric | PolyStrata with MTP | llama.cpp |
|---|---:|---:|
| Median server decode (tokens/s) | 26.45 | 25.76 |
| Median client stream rate after first text (tokens/s) | 26.21 | 25.76 |
| Short median first text (s) | 0.69 | 0.76 |
| Short median full reply (s) | 5.56 | 5.70 |
| Longer median first text (s) | 2.98 | 3.65 |
| Longer median full reply (s) | 7.56 | 8.64 |
| Sum of eight replies (s) | 52.65 | 54.39 |
| Median total VRAM after replies (GiB) | 114.03 | 107.78 |

Both ran locally on loopback, one at a time, with 24 CPU threads,
16,384 context, one stream, temperature zero and 128 tokens per reply.
The first two arithmetic checks for each engine returned 42 and were excluded.
The same five science prompts (33–36 tokens) and three weather prompts
(929–931 tokens) used above were rendered with an empty, closed thinking
block. The GGUF template normally leaves it open even with thinking disabled.
We changed the local extracted Jinja template for PolyStrata chat and used
the equivalent raw prompt for llama.cpp completions. Rendered text and input
token counts matched for every pair. No prompt tokens were reused.
All eight outputs differed in wording. Quality was not scored.

PolyStrata accepted 562 of 691 proposed tokens (81.3%, including any lookup
drafts). The cards held layers 0–11, 12–22, 23–33 and 34–44. The engine
reported 11,095 of 12,384 routed experts in VRAM (91.3 GiB). Its read-only
mount prevented saving updated expert counts. The first two timed prompts
were slower than llama.cpp and the remaining six faster. Longer prompts
showed the clearest advantage. One pass is insufficient to establish a
reliable 2.7% decode advantage.

The original HIP build of strata-poly stalled under memory pressure
during load and was stopped after about ten minutes. A local build
(PolyStrata 2bf0c4a, ROCm 7.2.0, gfx1030) staged expert uploads through a
reusable CPU buffer and synchronized each transfer during the initial fill.
That build reported loading in 85.7 s. llama.cpp used `--load-mode none`
and automatic GPU placement and reported loading at 107 s. The runs
had different file-cache states, so these startup numbers are diagnostic.
Neither GLM endpoint was added to the 8011 catalog.


## GLM-5.3-Flash with 131,072 input tokens on four V620s

This follow-up used the same verified GSQ-RCO 3.0-bit model, HIP builds,
buffered PolyStrata loader and closed thinking block as the 16K comparison.
Both servers had a 135,168-token context so that 131,072 tokens of input
would leave 4,096 tokens for the answer. PolyStrata held back eight of
those tokens internally. Each engine processed one stream at temperature
zero with 24 CPU threads, after a short arithmetic check. FancyLM inference
on 8011 was paused for these local tests and resumed afterward.

The task was to review 69 local Go files, explain three synthetic incidents
and propose regression tests. The incident IDs began near tokens 2,835,
64,735 and 122,576. Both successful runs reported exactly 131,072 input
tokens, zero cached tokens and a natural stop. Rates are server timings.
Times to first text and completion are client measurements excluding model
load. VRAM totals use the maximum sum sampled every five seconds.

| Metric | PolyStrata with MTP, retry | llama.cpp, standard decoding |
|---|---:|---:|
| Prompt processing (tokens/s) | 302.80 | 138.74 |
| First text | 7m 13s | 15m 45s |
| Decode (tokens/s) | 25.20 | 14.72 |
| Output tokens | 1,116 | 1,362 |
| Complete review | 7m 57s | 17m 17s |
| Peak sampled VRAM (GiB) | 114.08 | 110.79 |
| Correct ID and symptom pairs | 3/3 | 3/3 |

The original PolyStrata settings produced first text after 442.84 seconds
then stalled at 27 generated tokens. The server reported a 91-second
silence and terminated the request at about 546 seconds. Its watchdog
monitors the Docker launcher, so this does not prove the engine itself
was idle. The successful retry added `--no-graphs --expert-swaps 0
--prompt-cache 0` and set `STRATA_ENGINE_STALL_S=240` in the server
environment. No single cause was established. It placed 10,884 of 12,384
experts in VRAM, accepted 664 of 857 draft tokens (77.5% including any
lookup drafts) and reported a 90.2% expert cache hit rate. llama.cpp
used `--no-context-shift` and a 7,200-second timeout.

Both replies correctly linked the pause, placement and cancellation
symptoms to the relevant functions. Retrieval alone does not establish
code accuracy. For example, the PolyStrata reply attributed the freshness
comparison to GPUCards. The timestamp comparison actually runs in
attemptPlacement in internal/router/placement.go. The llama.cpp response
distinguished direct unloads from placement evictions.

PolyStrata processed the prompt 2.18 times as fast and decoded 1.71 times
as fast in the successful comparison. Total times include different
answer lengths. This is one completed review per configuration. Concurrent
sessions, follow-up cache reuse and sustained reliability remain untested.


## GLM-5.3-Flash with MTP on three versus four V620s

The three-card run used the successful four-card 135,168-token profile
above with only the GPU list and log path changed. HIP devices 0–2 held
layers 0–14, 15–30 and 31–44. Device 3 remained idle in every five-second
sample. The worker used 24 CPU threads. The original expert profile was
read-only for both trials. Neither trial saved updated routing counts.

| Metric | Three V620s | Four V620s |
|---|---:|---:|
| Input tokens, uncached | 131,072 | 131,072 |
| Prompt processing (tokens/s) | 307.3 | 302.8 |
| Time to first text | 7m 07s | 7m 13s |
| Server decode (tokens/s) | 18.7 | 25.2 |
| Client stream after first text (tokens/s) | 18.74 | 25.26 |
| Output tokens | 1,203 | 1,116 |
| Complete review | 8m 11s | 7m 57s |
| Drafts accepted | 686/884 | 664/857 |
| Experts in VRAM out of 12,384 | 7,923 | 10,884 |
| Expert cache hit rate | 70.5% | 90.2% |
| Peak sampled VRAM on selected cards (GiB) | 85.55 | 114.08 |

Both runs reached a natural stop and retrieved all three incident IDs
with the correct symptoms. Three GPUs reduced generation throughput
by 25.8%. At these rates, 1,000 generated tokens take about 53 seconds
on three cards and 40 on four. Most of this single review was spent on
prompt processing. The six-second first-text difference is too small
to establish a prompt processing advantage from one pass per configuration.
There was no simultaneous workload on the fourth card. Inference on port
8011 was paused during the test and resumed afterward.

To repeat the three-card run using the local REPRODUCE128.md instructions,
use poly3.json in place of polyretry.json and a fresh client run name
beginning with poly. The saved comparison is comparison128-3-vs-4.csv.
