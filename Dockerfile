# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS build
WORKDIR /src
RUN apk add --no-cache ca-certificates
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=0.1.0
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w -X github.com/rdatabase/rdatabase/internal/version.Version=${VERSION} -X github.com/rdatabase/rdatabase/internal/version.Commit=${COMMIT} -X github.com/rdatabase/rdatabase/internal/version.Date=${BUILD_DATE}" \
    -o /out/rdatabase ./cmd/rdatabase

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S rdb && adduser -S -G rdb -H -s /sbin/nologin rdb
COPY --from=build /out/rdatabase /usr/local/bin/rdatabase
USER rdb
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/rdatabase"]
