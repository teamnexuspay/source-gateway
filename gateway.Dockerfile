# A NexusPay gateway. GATEWAY selects the binary:
#   gateway (both modules, default) | source-gateway | destination-gateway | nexusctl
#   docker build -f gateway.Dockerfile --build-arg GATEWAY=source-gateway -t nexuspay/source-gateway .
FROM golang:1.24 AS build
ARG GATEWAY=gateway
WORKDIR /src
COPY . .
RUN go mod tidy && CGO_ENABLED=0 go build -trimpath -o /out/app ./cmd/${GATEWAY}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
EXPOSE 8443
ENTRYPOINT ["/app"]
CMD ["-config", "/etc/nexuspay/gateway.json"]
