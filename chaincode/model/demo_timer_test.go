// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// The live timer pass must never delete or act on demo deadlines: they belong to the demo pass.
func TestIsDemoKeySeparatesPartitions(t *testing.T) {
	cases := map[string]bool{
		"\x00deadline\x00demo\x001795858205000\x00u\x00": true,
		"\x00deadline\x001795858205000\x00u\x00":         false,
		"\x00invest\x00demo\x001795858205000\x00u\x00":   true,
		"\x00ldeadline\x001795858205000\x00id\x00":       false,
	}
	for key, want := range cases {
		if got := isDemoKey(key); got != want {
			t.Errorf("isDemoKey(%q) = %t, want %t", key, got, want)
		}
	}
}
