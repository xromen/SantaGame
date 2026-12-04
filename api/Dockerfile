FROM golang:1.27.4-alpine3.24 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/santa-api ./cmd/server

FROM alpine:3.24

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S -g 10001 app \
    && adduser -S -D -H -u 10001 -G app app \
    && mkdir -p /data/uploads \
    && chown -R app:app /data

WORKDIR /app
COPY --from=build --chown=app:app /out/santa-api /app/santa-api
COPY --from=build --chown=app:app /src/migrations /app/migrations

USER app:app
EXPOSE 8080
ENTRYPOINT ["/app/santa-api"]
