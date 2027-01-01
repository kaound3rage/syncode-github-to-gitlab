# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -buildvcs=false \
    -tags netgo,osusergo \
    -ldflags "-s -w -buildid= -X main.version=${VERSION}" \
    -o /out/syncode .

FROM alpine:3.22
RUN apk add --no-cache git ca-certificates \
    && addgroup -S -g 10001 syncode \
    && adduser -S -D -H -u 10001 -G syncode syncode \
    && install -d -m 750 -o syncode -g syncode /data

COPY --from=build /out/syncode /usr/local/bin/syncode

ENV SYNCODE_ADDR=0.0.0.0:8080 \
    SYNCODE_DATA_DIR=/data

WORKDIR /data
USER 10001:10001
EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["syncode"]
