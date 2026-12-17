# Disposable test engine only. Build from the repository root.
FROM za40:install
USER root
RUN openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
    -subj /CN=gateway.test -addext subjectAltName=DNS:gateway.test \
    -out /etc/ssl/certs/ca-certificates.crt -keyout /opt/test.key && chown agent /opt/test.key
COPY tests/frameworks/chat.py tests/runtime/loopback.py /opt/
RUN chmod 0444 /opt/chat.py /opt/loopback.py
USER agent
CMD ["python", "/opt/loopback.py"]
