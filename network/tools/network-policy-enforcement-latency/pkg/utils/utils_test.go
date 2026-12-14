/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package utils

import (
	"slices"
	"testing"
)

func TestCurlCommand(t *testing.T) {
	testCases := []struct {
		ip   string
		port int
		want []string
	}{
		{ip: "10.0.0.1", port: 80, want: []string{"curl", "-g", "--connect-timeout", "1", "10.0.0.1:80"}},
		{ip: "2001:db8::1", port: 8080, want: []string{"curl", "-g", "--connect-timeout", "1", "[2001:db8::1]:8080"}},
	}
	for _, tc := range testCases {
		if got := curlCommand(tc.ip, tc.port); !slices.Equal(got, tc.want) {
			t.Errorf("curlCommand(%q, %d) = %q, want %q", tc.ip, tc.port, got, tc.want)
		}
	}
}
