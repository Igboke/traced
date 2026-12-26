# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/traced ./cmd/traced

FROM alpine:3.21
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /out/traced /usr/local/bin/traced
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/traced"]
