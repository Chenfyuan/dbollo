# syntax=docker/dockerfile:1
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/server/internal/webui/dist ./internal/webui/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/dbollo ./cmd/dbollo

FROM alpine:3.20
RUN adduser -D -u 10001 dbollo && mkdir -p /data && chown dbollo /data
COPY --from=server /out/dbollo /usr/local/bin/dbollo
USER dbollo
VOLUME ["/data"]
EXPOSE 8080
ENV DBOLLO_ADDR=:8080 DBOLLO_DATA=/data
HEALTHCHECK --interval=15s --timeout=3s CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/dbollo"]
