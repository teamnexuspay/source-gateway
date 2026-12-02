COMPONENT = source-gateway (or: destination-gateway) PORT = 8443 (destination-gateway: 8444) MODULE = run.Source (destination-gateway: run.Destination)

Goal: create teamnexuspay/COMPONENT as a copy of teamnexuspay/nexuspay-platform (branch main) that runs only the MODULE gateway. Work cheaply: run the shell steps below as written, don't regenerate or rewrite copied code, don't refactor, don't upgrade anything, don't run the YugabyteDB/Docker test locally (CI runs it), and stop after the PR is open. If a step fails, show me the error and wait; don't try alternatives on your own.

Prerequisites (already done by me): repo created (public, README, Apache-2.0), Actions allowed, Dependency graph on, this Codespace opened on teamnexuspay/COMPONENT, nexuspay-platform PR #1 merged.

Step 1: copy (one commit: "Copy shared code from nexuspay-platform")
bash
set -e
cd /workspaces/COMPONENT
git checkout -b feat/COMPONENT
git clone --depth 1 https://github.com/teamnexuspay/nexuspay-platform /tmp/platform
rsync -a --exclude .git --exclude README.md --exclude LICENSE \
  --exclude cmd/platform-ops --exclude configtx --exclude organizations --exclude collections \
  --exclude seed --exclude scripts --exclude 'k8s/nexuspay-platform' --exclude config/gateway-platform.example.json \
  /tmp/platform/ ./
grep -rl 'github.com/teamnexuspay/nexuspay-platform' --include='*.go' --include=go.mod . \
  | xargs sed -i 's#github.com/teamnexuspay/nexuspay-platform#github.com/teamnexuspay/COMPONENT#g'
go build ./... && go vet ./...
git add -A && git commit -m "Copy shared code from nexuspay-platform"

(chaincode/ stays as a library: the gateways use its types and the in-memory ledger for the mock profile. cmd/chaincode is not deployed from this repo; delete only that directory.)

Step 2: make it COMPONENT (one commit: "Run as COMPONENT")

Only these edits:

rm -rf cmd/chaincode and create cmd/COMPONENT/main.go:
go
// SPDX-License-Identifier: Apache-2.0

// Command COMPONENT runs the NexusPay COMPONENT.
package main

import "github.com/teamnexuspay/COMPONENT/internal/gateway/run"

func main() { run.Main(MODULE) }
config/gateway-ci.json: copy of config/gateway.example.json with "listen": ":PORT" and empty delivery.cert, delivery.key, delivery.ca (CI smoke/ZAP run with -plain-http, profile mock).
Dockerfile: build only ./cmd/COMPONENT into the runtime stage, EXPOSE PORT, keep everything else.
.github/workflows/*.yml, buildspec.yml: replace nexuspay-platform with COMPONENT, platform-ops with COMPONENT, gateway-platform.example.json with gateway-ci.json, port 8445 with PORT. Keep YUGABYTE_TEST_ENABLED: "1" in ci.yml.
k8s/COMPONENT/: copy /tmp/platform/k8s/nexuspay-platform/*, rename every nexuspay-platform to COMPONENT, port 8445 to PORT, keep image: PLATFORM_IMAGE renamed to COMPONENT_IMAGE (and the same placeholder in buildspec.yml's sed). replicas: 1. destination-gateway only: env TIMER_OWNER=destination (the 60-second timers run here, nowhere else). source-gateway only: env FXP_CALLBACK_SECRET from the ExternalSecret.
README.md: replace with a short one: what COMPONENT does (MODULE of NexusPay), PORT, profiles local/mock/demo/prod, YugabyteDB in demo/prod, X-Demo-Mode carried through, how to run (go run ./cmd/COMPONENT -config config/gateway.example.json), build and deploy files. Then:
bash
go build ./... && go vet ./... && go test ./... -count=1
grep -rn "nexuspay-platform\|platform-ops\|8445" --exclude-dir=.git . | grep -v "github.com/teamnexuspay/nexuspay-platform" || echo CLEAN
git add -A && git commit -m "Run as COMPONENT"
git push -u origin feat/COMPONENT
gh pr create --draft --base main --title "COMPONENT from nexuspay-platform" \
  --body "Copied from nexuspay-platform main (commit: $(git -C /tmp/platform rev-parse --short HEAD)); step 2 adds the entry point, CI config, Docker, buildspec, k8s and README. CI validates the YugabyteDB test."

(go test skips the YugabyteDB test locally; that is expected.)

Stop here and give me the PR link. Don't fix CI failures on your own: show me the failing job's last lines.