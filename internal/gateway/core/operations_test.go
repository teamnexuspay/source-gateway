// SPDX-License-Identifier: Apache-2.0

package core

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestModeDefaultsAndRejectsUnknownValues(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  string
		ok    bool
	}{{"", "live", true}, {"?mode=demo", "demo", true}, {"?mode=staging", "", false}} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest("GET", "/v1/operational-transactions"+tc.query, nil)
		mode, ok := requestMode(recorder, request)
		if mode != tc.want || ok != tc.ok {
			t.Errorf("requestMode(%q) = %q, %t; want %q, %t", tc.query, mode, ok, tc.want, tc.ok)
		}
		if !tc.ok && recorder.Code != 400 {
			t.Errorf("invalid mode status = %d, want 400", recorder.Code)
		}
	}
}

func TestReportDownloadNameRejectsPathsAndTraversal(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{{"NEXUS_CAMT054_PARTICIPANT_20261201_v1_1.xml", true}, {"DEMO_NEXUS_CAMT054_PARTICIPANT.xml", true},
		{"../report.xml", false}, {"NEXUS_CAMT054/../../secret.xml", false}, {"report.xml%0d%0a.txt", false}} {
		if got := reportName.MatchString(tc.name) && !strings.Contains(tc.name, ".."); got != tc.want {
			t.Errorf("report name %q accepted=%t, want %t", tc.name, got, tc.want)
		}
	}
}

