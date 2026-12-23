# Stage 1: Build the binary
FROM golang:1.27.5-alpine AS builder
WORKDIR /app

# Install dependencies for CGO + sqlite3
RUN apk add --no-cache git gcc musl-dev

# Copy Go modules
COPY go.* .
RUN go mod download

# Copy source
COPY predicateconfig/ ./predicateconfig/
COPY rdfgen/ ./rdfgen/
COPY exporter/main.go ./main.go
ENV CGO_ENABLED=1
RUN go build -o /rdf-exporter ./main.go

# Stage 2: Minimal runtime image
FROM alpine:3.25.1
ARG VERSION
ENV VERSION=$VERSION

# Install ca-certificates + busybox cron
RUN apk add --no-cache ca-certificates bash busybox-extras procps

# Copy the built binary
COPY --from=builder /rdf-exporter /usr/local/bin/rdf-exporter

COPY exporter/crontab /etc/crontabs/root
COPY exporter/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh

CMD ["/usr/local/bin/entrypoint.sh"]
