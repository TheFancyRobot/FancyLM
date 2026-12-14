FROM ghcr.io/ggml-org/llama.cpp:server-cuda@sha256:1bee19406ea656879348cc0ac02cc5292d76a25e9d73afcc8c26e15871cca979 AS engine

FROM gcc:14-bookworm AS build
WORKDIR /src
RUN git init -q \
    && git fetch --depth=1 https://github.com/ggml-org/llama.cpp.git a48159cd9903ccaaa585f393ec086a0a921d89b5 \
    && git checkout --detach FETCH_HEAD
COPY docker/patches/llama-fit-server-print.patch /tmp/fit.patch
COPY --from=engine /app/libllama-common.so.1.1.1 /app/libllama.so.1.1.1 /app/libggml-base.so.1.2.0 /engine/
RUN git apply /tmp/fit.patch \
    && g++ -std=c++17 -O2 -fPIC -shared -Wl,-z,defs -Wl,-rpath,'$ORIGIN' \
      -Iinclude -Iggml/include -Icommon -Ivendor tools/fit-params/fit-params.cpp \
      -L/engine -l:libllama-common.so.1.1.1 -l:libllama.so.1.1.1 -l:libggml-base.so.1.2.0 \
      -o /tmp/libllama-fit-params-impl.so

FROM engine AS check
COPY --from=build /tmp/libllama-fit-params-impl.so /app/libllama-fit-params-impl.so
COPY docker/test-llama-server-fit.py /tmp/test-llama-server-fit.py
RUN --network=none LD_LIBRARY_PATH=/usr/local/cuda/compat:/usr/local/cuda/lib64 \
    python3 /tmp/test-llama-server-fit.py

FROM engine
COPY --from=check /app/libllama-fit-params-impl.so /app/libllama-fit-params-impl.so
