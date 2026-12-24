FROM docker.io/library/node:26-alpine AS page
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web ./
RUN npm run build

FROM docker.io/library/golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=page /web/dist web/dist
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /wardend ./cmd/wardend && mkdir /data

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /wardend /wardend
COPY --from=build --chown=65532:65532 /data /data
USER 65532:65532
ENV WARDEND_DB=/data/wardend.db
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["/wardend"]
