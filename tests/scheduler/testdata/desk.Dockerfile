FROM ghcr.io/ggml-org/llama.cpp@sha256:e3f7294ef852457f7eaebcd34bf021e26a5d3433d5f8f01183787debd3e109ca AS inference
FROM za40:loop
COPY --from=inference /app /app
COPY --from=inference /usr/lib/*/libgomp.so.1.* /app/libgomp.so.1
ENV LD_LIBRARY_PATH=/app
COPY --chmod=0444 tests/scheduler/testdata/inference.py /opt/
COPY --from=model --chmod=0444 model.gguf /model.gguf
RUN echo '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db  /model.gguf' | sha256sum -c -
CMD ["python", "/opt/inference.py"]
