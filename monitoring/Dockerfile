FROM telegraf:1.41.0-alpine
RUN apk add --no-cache openssh-client && adduser -D -u 1000 puller
USER 1000
