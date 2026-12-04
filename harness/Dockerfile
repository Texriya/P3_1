FROM golang:1.22-alpine AS build
WORKDIR /src
COPY harness/go.mod ./go.mod
COPY harness/cmd ./cmd
COPY harness/golden ./golden
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /harness ./cmd/engine
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /mock-services ./cmd/mockservices

FROM alpine:3.21
RUN adduser -D -H harness
RUN mkdir -p /state && chown harness:harness /state
COPY --from=build /harness /usr/local/bin/harness
COPY --from=build /mock-services /usr/local/bin/mock-services
COPY --from=build /src/golden /harness/golden
USER harness
ENTRYPOINT ["/usr/local/bin/harness"]
