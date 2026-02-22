FROM golang:1.25-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /ordersvc ./cmd/ordersvc

FROM alpine:3.20
RUN adduser -D -g '' appuser
USER appuser
WORKDIR /app

COPY --from=build /ordersvc /usr/local/bin/ordersvc
COPY migrations ./migrations

EXPOSE 8080
CMD ["ordersvc"]
