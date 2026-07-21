FROM golang:1.24-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/backend .

FROM alpine:3.22

RUN apk add --no-cache ca-certificates wget \
    && wget -q https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem \
        -O /etc/ssl/certs/aws-rds-global-bundle.pem \
    && chmod 0444 /etc/ssl/certs/aws-rds-global-bundle.pem \
    && addgroup -S app \
    && adduser -S -G app app

COPY --from=builder /out/backend /usr/local/bin/backend

USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/backend"]
