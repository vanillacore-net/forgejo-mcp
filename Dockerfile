FROM docker.io/library/golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY *.go ./
RUN go test ./... && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /server .
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /server /forgejo-mcp
USER 65532:65532
ENTRYPOINT ["/forgejo-mcp"]
