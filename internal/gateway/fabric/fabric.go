// SPDX-License-Identifier: Apache-2.0

// Package fabric implements core.Ledger with the Hyperledger Fabric Gateway client against
// Drunix peers. One gRPC connection is shared; each served organisation gets its own gateway
// session signed with its own identity.
package fabric

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/hyperledger/fabric-gateway/pkg/client"
	"github.com/hyperledger/fabric-gateway/pkg/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/teamnexuspay/source-gateway/chaincode/model"
	"github.com/teamnexuspay/source-gateway/internal/gateway/core"
	"github.com/teamnexuspay/source-gateway/internal/operationalstore"
)

// Ledger is a core.Ledger over Fabric.
type Ledger struct {
	conn        *grpc.ClientConn
	channel     string
	chaincode   string
	eventsMSP   string
	checkpoints operationalstore.Store
	mu          sync.Mutex
	gws         map[string]*client.Gateway
}

// Open connects to the peer and loads each organisation's identity.
func Open(c *core.Config, checkpoints operationalstore.Store) (*Ledger, error) {
	pem, err := os.ReadFile(c.Fabric.PeerTLSCA)
	if err != nil {
		return nil, fmt.Errorf("peer TLS CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("peer TLS CA: no certificates in %s", c.Fabric.PeerTLSCA)
	}
	conn, err := grpc.NewClient(c.Fabric.Peer, grpc.WithTransportCredentials(credentials.NewClientTLSFromCert(pool, c.Fabric.HostOverride)))
	if err != nil {
		return nil, fmt.Errorf("peer connection: %w", err)
	}
	l := &Ledger{conn: conn, channel: c.Fabric.Channel, chaincode: c.Fabric.Chaincode, eventsMSP: c.Fabric.EventsMSP,
		checkpoints: checkpoints, gws: map[string]*client.Gateway{}}
	orgs := append([]core.Org(nil), c.Orgs...)
	if c.Hub != nil {
		orgs = append(orgs, *c.Hub)
	}
	if len(c.Fabric.IdentityMSPs) > 0 {
		allowed := make(map[string]bool, len(c.Fabric.IdentityMSPs))
		for _, msp := range c.Fabric.IdentityMSPs {
			allowed[msp] = true
		}
		filtered := orgs[:0]
		for _, o := range orgs {
			if allowed[o.MSP] {
				filtered = append(filtered, o)
				delete(allowed, o.MSP)
			}
		}
		if len(allowed) != 0 {
			l.Close()
			return nil, fmt.Errorf("fabric identity configuration references unknown MSP(s)")
		}
		orgs = filtered
	}
	for _, o := range orgs {
		if err := l.add(o); err != nil {
			l.Close()
			return nil, fmt.Errorf("%s: %w", o.MSP, err)
		}
	}
	if l.eventsMSP == "" && len(orgs) > 0 {
		l.eventsMSP = orgs[0].MSP
	}
	return l, nil
}

func (l *Ledger) add(o core.Org) error {
	certPEM, err := os.ReadFile(o.CertPath)
	if err != nil {
		return err
	}
	cert, err := identity.CertificateFromPEM(certPEM)
	if err != nil {
		return err
	}
	id, err := identity.NewX509Identity(o.MSP, cert)
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(o.KeyPath)
	if err != nil {
		return err
	}
	key, err := identity.PrivateKeyFromPEM(keyPEM)
	if err != nil {
		return err
	}
	sign, err := identity.NewPrivateKeySign(key)
	if err != nil {
		return err
	}
	gw, err := client.Connect(id, client.WithSign(sign), client.WithClientConnection(l.conn),
		client.WithEvaluateTimeout(5*time.Second), client.WithEndorseTimeout(15*time.Second),
		client.WithSubmitTimeout(5*time.Second), client.WithCommitStatusTimeout(time.Minute))
	if err != nil {
		return err
	}
	l.gws[o.MSP] = gw
	return nil
}

// Close ends all sessions and the connection.
func (l *Ledger) Close() {
	for _, gw := range l.gws {
		gw.Close()
	}
	if l.conn != nil {
		l.conn.Close()
	}
}

func (l *Ledger) contract(msp string) (*client.Contract, error) {
	l.mu.Lock()
	gw, ok := l.gws[msp]
	l.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no identity for %s", msp)
	}
	return gw.GetNetwork(l.channel).GetContract(l.chaincode), nil
}

// Submit endorses, orders and waits for the commit of a transaction signed as msp.
func (l *Ledger) Submit(ctx context.Context, msp, fn string, args []string, transient map[string][]byte) ([]byte, error) {
	c, err := l.contract(msp)
	if err != nil {
		return nil, err
	}
	opts := []client.ProposalOption{client.WithArguments(args...)}
	if len(transient) > 0 {
		opts = append(opts, client.WithTransient(transient))
	}
	return c.SubmitWithContext(ctx, fn, opts...)
}

// Evaluate runs a query as msp.
func (l *Ledger) Evaluate(ctx context.Context, msp, fn string, args ...string) ([]byte, error) {
	c, err := l.contract(msp)
	if err != nil {
		return nil, err
	}
	return c.EvaluateWithContext(ctx, fn, client.WithArguments(args...))
}

// Events follows the nexuspay chaincode events, resuming from a file checkpoint, and records
// each event as done only after handle succeeds (at-least-once delivery).
func (l *Ledger) Events(ctx context.Context, checkpoint string, handle func(model.Event) error) error {
	l.mu.Lock()
	gw, ok := l.gws[l.eventsMSP]
	l.mu.Unlock()
	if !ok {
		return fmt.Errorf("no identity for events (%s)", l.eventsMSP)
	}
	block, txID, err := l.checkpoints.LoadCheckpoint(ctx, checkpoint)
	if err != nil {
		return err
	}
	cp := &checkpointReader{blockNumber: block, transactionID: txID}
	events, err := gw.GetNetwork(l.channel).ChaincodeEvents(ctx, l.chaincode, client.WithCheckpoint(cp))
	if err != nil {
		return err
	}
	for e := range events {
		if e.EventName == model.EventName {
			var ev model.Event
			if err := json.Unmarshal(e.Payload, &ev); err != nil {
				return fmt.Errorf("event in tx %s: %w", e.TransactionID, err)
			}
			if err := handle(ev); err != nil {
				return err
			}
		}
		if err := l.checkpoints.SaveCheckpoint(ctx, checkpoint, e.BlockNumber, e.TransactionID); err != nil {
			return err
		}
	}
	return ctx.Err()
}

type checkpointReader struct {
	blockNumber   uint64
	transactionID string
}

func (c *checkpointReader) BlockNumber() uint64   { return c.blockNumber }
func (c *checkpointReader) TransactionID() string { return c.transactionID }

var _ core.Ledger = (*Ledger)(nil)
