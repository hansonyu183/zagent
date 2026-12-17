ARG BASE
FROM ${BASE}
ARG FRAMEWORK
USER root
RUN test "$(cat /opt/runtime/framework)" = "$FRAMEWORK" && ln -s /run/zagent/runtime.json /etc/zagent-runtime.json
LABEL com.zagent.rpc="${FRAMEWORK}"
USER agent
