FROM python:3.12-slim@sha256:5b5fe805d367f8f5a359ded6ab2652b7f9a206453ee6ee789c0045ba6ec15016
ARG FREEHAND_VERSION=0.1.5
RUN pip install --no-cache-dir "freehand-ai==$FREEHAND_VERSION" && freehand --version \
    && useradd --uid 10001 --home-dir /workspace agent && mkdir -p /workspace /opt/zagent && chown agent /workspace /opt/zagent
WORKDIR /workspace
USER agent
CMD ["sleep", "infinity"]
COPY --chmod=0444 runtime.py /opt/freehand-runtime.py
COPY --chmod=0444 memory.py /opt/freehand-memory.py
COPY --chmod=0444 tool.py /opt/tool.py
