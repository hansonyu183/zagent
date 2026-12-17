FROM ghcr.io/ggml-org/llama.cpp@sha256:e3f7294ef852457f7eaebcd34bf021e26a5d3433d5f8f01183787debd3e109ca AS inference
# Keep the inference image's newer libc private to its own loader.
RUN ldd /app/llama-server | awk '/ => \// {print $3}' | xargs cp -L -t /app && \
    cp -L /lib/ld-linux-*.so.* /app/loader
FROM za40:loop
COPY --from=inference /app /app
RUN /app/loader --library-path /app /app/llama-server --version
COPY --chmod=0444 tests/scheduler/testdata/inference.py /opt/
COPY --from=model --chmod=0444 model.gguf /model.gguf
RUN echo '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db  /model.gguf' | sha256sum -c -
CMD ["python", "/opt/inference.py"]
