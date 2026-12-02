// SPDX-License-Identifier: Apache-2.0

package core

import (
	"testing"
	"time"
)

func TestExampleConfig(t *testing.T) {
	c, err := LoadConfig("../../../config/gateway.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Delivery.Timeout) != 10*time.Second || time.Duration(c.TimerInterval) != time.Second || c.Hub.MSP != "NexusPayMSP" || len(c.Orgs) != 3 || !c.Orgs[2].Has(RoleFXP) {
		t.Fatalf("%+v", c)
	}
}
