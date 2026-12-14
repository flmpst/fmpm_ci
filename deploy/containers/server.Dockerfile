# syntax=docker/dockerfile:1

# ---- Web UI ---------------------------------------------------------------
FROM node:24-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# ---- Server binary --------------------------------------------------------
FROM golang:1.27-alpine AS build
WORKDIR /src
RUN apk add --no-cache git
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/forgecid ./cmd/forgecid

# ---- Runtime --------------------------------------------------------------
FROM alpine:3.22
RUN addgroup -g 10001 -S forgeci \
 && adduser -u 10001 -S -D -H -G forgeci forgeci \
 && apk add --no-cache ca-certificates tzdata
COPY --from=build /out/forgecid /usr/local/bin/forgecid
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/forgecid"]
CMD ["-config", "/etc/forgeci/server.toml"]
