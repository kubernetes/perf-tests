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

package networkpolicy

import (
	"slices"
	"testing"

	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/utils/ptr"
)

func TestGetBaseCIDR(t *testing.T) {
	testCases := []struct {
		octet  int
		isIPv6 bool
		want   string
	}{
		{octet: 0, isIPv6: false, want: "10.0.0.0/24"},
		{octet: 255, isIPv6: false, want: "10.0.255.0/24"},
		{octet: 0, isIPv6: true, want: "fd00:10::/64"},
		{octet: 1, isIPv6: true, want: "fd00:10:0:1::/64"},
		{octet: 255, isIPv6: true, want: "fd00:10:0:ff::/64"},
	}
	for _, tc := range testCases {
		if got := getBaseCIDR(tc.octet, tc.isIPv6); got != tc.want {
			t.Errorf("getBaseCIDR(%d, %t) = %q, want %q", tc.octet, tc.isIPv6, got, tc.want)
		}
	}
}

func TestGetAPIServerCIDRs(t *testing.T) {
	testCases := []struct {
		name   string
		slices []discoveryv1.EndpointSlice
		want   []string
	}{
		{
			name: "ipv4",
			slices: []discoveryv1.EndpointSlice{{
				AddressType: discoveryv1.AddressTypeIPv4,
				Endpoints: []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}},
					{Addresses: []string{"10.0.0.2"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}},
				},
			}},
			want: []string{"10.0.0.1/32", "10.0.0.2/32"},
		},
		{
			name: "ipv6 in multiple slices",
			slices: []discoveryv1.EndpointSlice{
				{AddressType: discoveryv1.AddressTypeIPv6, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"2001:db8::1"}}}},
				{AddressType: discoveryv1.AddressTypeIPv6, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"2001:db8::2"}}}},
			},
			want: []string{"2001:db8::1/128", "2001:db8::2/128"},
		},
		{
			name: "duplicate address is added once",
			slices: []discoveryv1.EndpointSlice{
				{AddressType: discoveryv1.AddressTypeIPv4, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}}}},
				{AddressType: discoveryv1.AddressTypeIPv4, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}}}},
			},
			want: []string{"10.0.0.1/32"},
		},
		{
			name: "not ready endpoint is skipped",
			slices: []discoveryv1.EndpointSlice{{
				AddressType: discoveryv1.AddressTypeIPv4,
				Endpoints: []discoveryv1.Endpoint{
					{Addresses: []string{"10.0.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(false)}},
					{Addresses: []string{"10.0.0.2"}},
				},
			}},
			want: []string{"10.0.0.2/32"},
		},
		{
			name:   "no endpoints",
			slices: []discoveryv1.EndpointSlice{{AddressType: discoveryv1.AddressTypeIPv4}},
			want:   nil,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := getAPIServerCIDRs(tc.slices); !slices.Equal(got, tc.want) {
				t.Errorf("getAPIServerCIDRs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetAPIServerPorts(t *testing.T) {
	testCases := []struct {
		name   string
		slices []discoveryv1.EndpointSlice
		want   []int32
	}{
		{
			name:   "no ports",
			slices: []discoveryv1.EndpointSlice{{AddressType: discoveryv1.AddressTypeIPv4}},
			want:   []int32{443, 80},
		},
		{
			name: "endpoint ports are added once",
			slices: []discoveryv1.EndpointSlice{
				{AddressType: discoveryv1.AddressTypeIPv6, Ports: []discoveryv1.EndpointPort{{Port: ptr.To[int32](6443)}, {Port: ptr.To[int32](443)}}},
				{AddressType: discoveryv1.AddressTypeIPv6, Ports: []discoveryv1.EndpointPort{{Port: ptr.To[int32](6443)}, {}}},
			},
			want: []int32{443, 80, 6443},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := getAPIServerPorts(tc.slices); !slices.Equal(got, tc.want) {
				t.Errorf("getAPIServerPorts() = %v, want %v", got, tc.want)
			}
		})
	}
}
