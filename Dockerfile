FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags="-s -w" -o /out/app .

# pg_dump for the backups, the same version as the database
FROM alpine:3.23
RUN apk add --no-cache ca-certificates tzdata postgresql17-client && adduser -D -u 10001 app && install -d -o app /data
COPY --from=build /out/app /app
USER app
WORKDIR /data
ENV DATA_DIR=/data LISTEN=:8080 GIN_MODE=release
EXPOSE 8080
ENTRYPOINT ["/app"]
