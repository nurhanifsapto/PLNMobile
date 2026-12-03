FROM golang:alpine AS builder
ENV GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /pln-web .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata wget
ENV TZ=Asia/Jakarta
ENV PLN_LISTEN=0.0.0.0:8787
ENV PLN_VAULT=/app/data/go/state.enc
WORKDIR /app
COPY --from=builder /pln-web /app/pln-web
RUN mkdir -p /app/data/go
EXPOSE 8787
VOLUME ["/app/data"]
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8787/api/health >/dev/null 2>&1 || exit 1
ENTRYPOINT ["/app/pln-web"]
CMD ["serve"]
