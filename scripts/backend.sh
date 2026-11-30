#!/usr/bin/env bash
# Start the local llama.cpp backend that qh talks to.
#
# The bare llama-server invocation is unwieldy: the binary is 12 KB and links
# its real work out to .so files beside it, so LD_LIBRARY_PATH must include
# build/bin, and the model path is a 180-character HF cache snapshot glob.
#
# Override any of these via env:
#   LLAMA_BIN_DIR  MODEL_GLOB  PORT  CTX_SIZE  NGL
#
# 32k context costs ~5 GB of KV cache on this machine and leaves ~4 GB spare.
# It is worth it: the limit on grounding was never the model, it was this flag.
# --parallel 1 because this is single-user — extra slots only add LRU churn
# and split the prompt cache that makes large refs affordable.
#
# NGL=99 (offload everything) is pinned deliberately, and it DOES suppress
# llama.cpp's own memory-fit check, which says so on startup:
#   "failed to fit params to free device memory: n_gpu_layers already set
#    by user to 99, abort"
# That warning was taken at face value once and the pin removed. Measured
# result: auto-fit chose a conservative split that left layers on the CPU and
# generation fell from ~32 tok/s to ~11-16 tok/s — a 2-3x regression for a
# guardrail against a condition that does not apply, since full offload of a
# 2.4 GB model plus 4.5 GiB of KV has been verified to fit with ~4 GB spare.
#
# The guardrail matters only if CTX_SIZE goes up: the Vulkan heap caps around
# 11.3 GiB, below system RAM. Raising context means verifying the fit by hand,
# because this pin means nothing else will.
set -euo pipefail

LLAMA_BIN_DIR="${LLAMA_BIN_DIR:-$HOME/src/llama.cpp/build/bin}"
MODEL_GLOB="${MODEL_GLOB:-$HOME/.cache/huggingface/hub/models--*Qwen3*/snapshots/*/*.gguf}"
PORT="${PORT:-8080}"
CTX_SIZE="${CTX_SIZE:-32768}"
NGL="${NGL:-99}"

if [[ ! -x "$LLAMA_BIN_DIR/llama-server" ]]; then
	echo "no llama-server at $LLAMA_BIN_DIR" >&2
	exit 1
fi

# Resolve the glob; take the first match and say which, so a multi-model cache
# never silently serves the wrong weights.
shopt -s nullglob
models=($MODEL_GLOB)
shopt -u nullglob
if ((${#models[@]} == 0)); then
	echo "no model matched: $MODEL_GLOB" >&2
	exit 1
fi
model="${models[0]}"
if ((${#models[@]} > 1)); then
	echo "note: ${#models[@]} models matched, using $(basename "$model")" >&2
fi

if curl -sf --max-time 2 "http://127.0.0.1:$PORT/health" >/dev/null 2>&1; then
	echo "already running on port $PORT" >&2
	exit 0
fi

echo "serving $(basename "$model") on port $PORT" >&2
export LD_LIBRARY_PATH="$LLAMA_BIN_DIR:${LD_LIBRARY_PATH:-}"
exec "$LLAMA_BIN_DIR/llama-server" \
	-m "$model" \
	--port "$PORT" \
	--ctx-size "$CTX_SIZE" \
	${NGL:+--n-gpu-layers "$NGL"} \
	--parallel 1 \
	--no-webui \
	"$@"
