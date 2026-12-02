// SPDX-License-Identifier: Apache-2.0

// Command source-gateway runs the NexusPay source-gateway.
package main

import "github.com/teamnexuspay/source-gateway/internal/gateway/run"

func main() { run.Main(run.Source) }
