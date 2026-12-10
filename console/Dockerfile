# StockCount Tenant Console. Runs on the box with the docker socket (it starts the clients'
# stacks), so only expose it behind nginx-proxy with HTTPS and a strong password.
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /stockcount-console .

# docker CLI + compose plugin
FROM docker:27-cli
RUN docker compose version
COPY --from=build /stockcount-console /usr/local/bin/stockcount-console
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s CMD wget -qO- http://127.0.0.1:8090/health || exit 1
ENTRYPOINT ["stockcount-console"]
