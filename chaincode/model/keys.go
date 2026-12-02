// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strconv"
	"strings"
	"time"
)

// splitDeadline reads "\x00deadline\x00<ms>\x00<uetr>\x00" (Fabric composite key format).
func splitDeadline(key string) (string, time.Time, error) {
	parts := strings.Split(strings.Trim(key, "\x00"), "\x00")
	if len(parts) == 4 && parts[0] == "deadline" && parts[1] == "demo" {
		parts = append(parts[:1], parts[2:]...)
	}
	if len(parts) != 3 || parts[0] != "deadline" {
		return "", time.Time{}, errBadKey
	}
	ms, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, errBadKey
	}
	return parts[2], time.UnixMilli(ms).UTC(), nil
}

// isDemoKey reports whether a composite key is in the demo partition ("\x00type\x00demo\x00...").
func isDemoKey(key string) bool {
	parts := strings.Split(strings.Trim(key, "\x00"), "\x00")
	return len(parts) > 1 && parts[1] == "demo"
}
