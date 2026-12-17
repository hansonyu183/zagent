ARG BASE=za40:base
FROM ${BASE}
USER root
RUN ln -s /run/zagent/freehand.json /etc/zagent-freehand.json
LABEL com.zagent.freehand="1"
USER agent
