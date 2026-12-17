FROM node:24-bookworm-slim@sha256:115c0283a4266dd3efe6c0cd3841738842d8fd66fb8b4fd2eebbaee2ff7d27b8 AS packages
ARG FRAMEWORK
RUN case "$FRAMEWORK" in \
      codex) package=@openai/codex@0.177.1 ;; \
      pi) package=@earendil-works/pi-coding-agent@1.10.0 ;; \
      *) exit 1 ;; \
    esac && npm install --prefix /opt/runtime --global --ignore-scripts --no-audit --no-fund "$package" \
    && echo "$FRAMEWORK" >/opt/runtime/framework

FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016
RUN useradd --uid 10001 --home-dir /workspace agent && mkdir -p /workspace /opt/zagent && chown agent /workspace /opt/zagent
COPY --from=packages /usr/local/bin/node /usr/local/bin/node
COPY --from=packages /opt/runtime /opt/runtime
ENV PATH=/opt/runtime/bin:/usr/local/bin:/usr/bin:/bin
WORKDIR /workspace
USER agent
RUN "$(cat /opt/runtime/framework)" --version
CMD ["sleep", "infinity"]
COPY --chmod=0444 runtime.py /opt/agent-runtime.py
