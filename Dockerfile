FROM golang:1.26.11 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/chaincode ./cmd/chaincode \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/platform-ops ./cmd/platform-ops

FROM gcr.io/distroless/static-debian12:nonroot AS operations
COPY --from=build /out/platform-ops /app
ENV NEXUSPAY_PROFILE=demo
EXPOSE 8445
ENTRYPOINT ["/app"]
CMD ["-config", "/etc/nexuspay/platform.json"]

FROM gcr.io/distroless/static-debian12:nonroot AS chaincode
COPY --from=build /out/chaincode /chaincode
ARG CC_SERVER_PORT=9999
ENV CHAINCODE_SERVER_ADDRESS=0.0.0.0:9999
EXPOSE 9999
ENTRYPOINT ["/chaincode"]
