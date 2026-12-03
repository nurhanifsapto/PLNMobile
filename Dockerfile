FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /pln-web .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 10001 pln
ENV TZ=Asia/Jakarta
ENV PLN_LISTEN=0.0.0.0:8787
ENV PLN_VAULT=/app/data/go/state.enc
WORKDIR /app
COPY --from=builder /pln-web /app/pln-web
RUN mkdir -p /app/data/go && chown -R pln:pln /app
USER pln
EXPOSE 8787
VOLUME ["/app/data"]
ENTRYPOINT ["/app/pln-web"]
CMD ["serve"]
