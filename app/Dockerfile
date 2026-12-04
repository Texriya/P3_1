FROM golang:1.22-alpine AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY app ./app
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /pricing-engine ./app

FROM alpine:3.21
RUN adduser -D -H app
COPY --from=build /pricing-engine /usr/local/bin/pricing-engine
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/pricing-engine"]
