# NexusPay source-gateway

The source-gateway runs the `run.Source` modules of NexusPay and serves requests on port 8443. It supports the `local`, `mock`, `demo`, and `prod` profiles; `demo` and `prod` use YugabyteDB. The `X-Demo-Mode` header is carried through to downstream requests.

Run locally with:

```sh
go run ./cmd/source-gateway -config config/gateway.example.json
```

Build with `go build ./...`. Deployment assets are in `Dockerfile`, `buildspec.yml`, and `k8s/source-gateway/`.
