// SPDX-License-Identifier: Apache-2.0

// Command chaincode runs the nexuspay chaincode. With CHAINCODE_SERVER_ADDRESS set it runs as
// chaincode-as-a-service (how it runs on EKS, with Drunix's ccaas builder); otherwise the peer
// launches it the classic way (the Drunix test network's deployCC).
//
//	CHAINCODE_SERVER_ADDRESS  host:port the peers connect to, e.g. 0.0.0.0:9999
//	CHAINCODE_ID              package ID from `peer lifecycle chaincode queryinstalled`
//	CHAINCODE_TLS_DISABLED    "false" to enable TLS (default: disabled)
//	CHAINCODE_TLS_KEY, CHAINCODE_TLS_CERT, CHAINCODE_CLIENT_CA_CERT   PEM files when TLS is on
package main

import (
	"log"
	"os"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
	"github.com/hyperledger/fabric-contract-api-go/v2/contractapi"
	"github.com/teamnexuspay/source-gateway/chaincode/contract"
)

func main() {
	cc, err := contractapi.NewChaincode(&contract.NexusPay{})
	if err != nil {
		log.Fatalf("creating chaincode: %v", err)
	}
	cc.Info.Title = "nexuspay"
	cc.Info.Version = "0.2.0"

	addr := os.Getenv("CHAINCODE_SERVER_ADDRESS")
	if addr == "" {
		if err := cc.Start(); err != nil {
			log.Fatalf("starting chaincode: %v", err)
		}
		return
	}
	tls, err := tlsProperties()
	if err != nil {
		log.Fatalf("TLS settings: %v", err)
	}
	server := &shim.ChaincodeServer{CCID: os.Getenv("CHAINCODE_ID"), Address: addr, CC: cc, TLSProps: tls}
	log.Printf("nexuspay chaincode listening on %s", addr)
	if err := server.Start(); err != nil {
		log.Fatalf("chaincode server: %v", err)
	}
}

func tlsProperties() (shim.TLSProperties, error) {
	if os.Getenv("CHAINCODE_TLS_DISABLED") != "false" {
		return shim.TLSProperties{Disabled: true}, nil
	}
	var p shim.TLSProperties
	for _, f := range []struct {
		env string
		dst *[]byte
	}{{"CHAINCODE_TLS_KEY", &p.Key}, {"CHAINCODE_TLS_CERT", &p.Cert}, {"CHAINCODE_CLIENT_CA_CERT", &p.ClientCACerts}} {
		if path := os.Getenv(f.env); path != "" {
			b, err := os.ReadFile(path)
			if err != nil {
				return p, err
			}
			*f.dst = b
		}
	}
	return p, nil
}
