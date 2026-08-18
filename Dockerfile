FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/tool ./cmd/tool

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -S tool \
    && adduser -S -G tool tool \
    && mkdir -p /app/resources/backups /app/resources/templates /app/resources/openapi /app/resources/generated \
    && chown -R tool:tool /app
COPY --from=build /out/tool /usr/local/bin/tool
COPY --chown=tool:tool resources/ /app/resources/
USER tool
WORKDIR /app
VOLUME ["/app/resources"]
ENTRYPOINT ["/usr/local/bin/tool"]
CMD ["--help"]
