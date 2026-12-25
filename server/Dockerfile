# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/traced ./cmd/traced

FROM alpine:3.21
RUN addgroup -S app && adduser -S -G app app
COPY --from=build /out/traced /usr/local/bin/traced
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/traced"]
