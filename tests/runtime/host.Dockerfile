# Disposable test engine only. Build from the repository root.
ARG BASE=za40:install
FROM ${BASE}
USER root
RUN openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
    -addext basicConstraints=critical,CA:FALSE -subj /CN=gateway.test -addext subjectAltName=DNS:gateway.test \
    -out /etc/ssl/certs/ca-certificates.crt -keyout /opt/test.key && chown agent /opt/test.key
COPY tests/frameworks/codex_probe.py tests/frameworks/chat.py tests/runtime/loopback.py /opt/
RUN chmod 0444 /opt/codex_probe.py /opt/chat.py /opt/loopback.py
USER agent
CMD ["python", "/opt/loopback.py"]
