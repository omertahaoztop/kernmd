FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY --from=web-builder /src/internal/web/dist ./internal/web/dist
ARG VERSION=0.1.0-dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/kernmd ./cmd/kernmd

FROM alpine:3.25
RUN apk add --no-cache ca-certificates git tzdata \
  && addgroup -S -g 10001 kernmd \
  && adduser -S -D -H -u 10001 -G kernmd kernmd \
  && mkdir -p /vault /state \
  && chown -R kernmd:kernmd /vault /state
COPY --from=go-builder /out/kernmd /usr/local/bin/kernmd
USER kernmd
EXPOSE 7474
VOLUME ["/vault", "/state"]
ENV KERNMD_VAULT_PATH=/vault
ENV KERNMD_STATE_DIR=/state
ENV KERNMD_LISTEN_ADDR=:7474
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD wget -q --spider http://127.0.0.1:7474/api/v1/health || exit 1
ENTRYPOINT ["/usr/local/bin/kernmd"]
CMD ["serve"]
