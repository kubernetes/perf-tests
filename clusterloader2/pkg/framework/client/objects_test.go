/*
Copyright 2020 The Kubernetes Authors.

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

package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	apierrs "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/version"
)

func TestIsResourceQuotaError(t *testing.T) {
	testcases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "resource-quota error",
			err:  apierrs.NewConflict(schema.GroupResource{Resource: "resourcequotas"}, "gke-resource-quotas", fmt.Errorf("please apply your changes to the latest version and try again")),
			want: true,
		},
		{
			name: "non-resource-quota api error",
			err:  apierrs.NewBadRequest("XXX"),
			want: false,
		},
		{
			name: "non-api error",
			err:  fmt.Errorf("other resourcequotas error"),
			want: false,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isResourceQuotaConflictError(tc.err); tc.want != got {
				t.Errorf("want: %v, got: %v", tc.want, got)
			}
		})
	}
}

func TestIsRetryableAPIError(t *testing.T) {
	testcases := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "conflict resource-quota error",
			err:  apierrs.NewConflict(schema.GroupResource{Resource: "resourcequotas"}, "gke-resource-quotas", fmt.Errorf("please apply your changes to the latest version and try again")),
			want: true,
		},
		{
			name: "conflict non-resource-quota error",
			err:  apierrs.NewConflict(schema.GroupResource{Resource: "pods"}, "my-pod", fmt.Errorf("please apply your changes to the latest version and try again")),
			want: false,
		},
		{
			name: "non-conflict resource-quota error",
			err:  apierrs.NewAlreadyExists(schema.GroupResource{Resource: "resourcequotas"}, "gke-resource-quotas"),
			want: false,
		},
		{
			name: "other error",
			err:  fmt.Errorf("XXX"),
			want: false,
		},
		{
			name: "other resourcequotas error",
			err:  fmt.Errorf("other resourcequotas error"),
			want: false,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsRetryableAPIError(tc.err); tc.want != got {
				t.Errorf("want: %v, got: %v", tc.want, got)
			}
		})
	}
}

func TestIsRetryableNetError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
		{
			name: "http2: client connection lost",
			err:  errors.New("http2: client connection lost"),
			want: true,
		},
		{
			name: "url.Error wrapping http2: client connection lost",
			err: &url.Error{
				Op:  "Get",
				URL: "https://apiserver/version",
				Err: errors.New("http2: client connection lost"),
			},
			want: true,
		},
		{
			name: "wrapped url.Error with http2: client connection lost",
			err: fmt.Errorf("request failed: %w", &url.Error{
				Op:  "Get",
				URL: "https://apiserver/version",
				Err: errors.New("http2: client connection lost"),
			}),
			want: true,
		},
		{
			name: "url.Error wrapping context.DeadlineExceeded",
			err: &url.Error{
				Op:  "Get",
				URL: "https://apiserver/version",
				Err: context.DeadlineExceeded,
			},
			want: true,
		},
		{
			name: "url.Error wrapping non-retryable error",
			err: &url.Error{
				Op:  "Get",
				URL: "https://apiserver/version",
				Err: errors.New("http2: some other error"),
			},
			want: false,
		},
		{
			name: "http2: some other error",
			err:  errors.New("http2: some other error"),
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsRetryableNetError(tt.err); got != tt.want {
				t.Errorf("IsRetryableNetError() = %v, want %v", got, tt.want)
			}
		})
	}
}

type fakeServerVersionClient struct {
	errs   []error
	result *version.Info
	calls  int
}

func (f *fakeServerVersionClient) ServerVersion() (*version.Info, error) {
	idx := f.calls
	f.calls++
	if idx < len(f.errs) && f.errs[idx] != nil {
		return nil, f.errs[idx]
	}
	return f.result, nil
}

func TestGetServerVersion(t *testing.T) {
	wantVersion := &version.Info{Major: "1", Minor: "37", GitVersion: "v1.37.0"}
	http2LostErr := &url.Error{
		Op:  "Get",
		URL: "https://apiserver/version",
		Err: errors.New("http2: client connection lost"),
	}
	eofErr := &url.Error{
		Op:  "Get",
		URL: "https://apiserver/version",
		Err: io.EOF,
	}
	permanentErr := apierrs.NewForbidden(schema.GroupResource{Resource: "version"}, "", errors.New("forbidden"))

	t.Run("succeeds on first attempt", func(t *testing.T) {
		fc := &fakeServerVersionClient{result: wantVersion}
		got, err := GetServerVersion(fc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diff := cmp.Diff(wantVersion, got); diff != "" {
			t.Errorf("version mismatch (-want +got):\n%s", diff)
		}
		if fc.calls != 1 {
			t.Errorf("calls = %d, want 1", fc.calls)
		}
	})

	t.Run("retries transient http2 client connection lost", func(t *testing.T) {
		fc := &fakeServerVersionClient{
			errs:   []error{http2LostErr},
			result: wantVersion,
		}
		got, err := GetServerVersion(fc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diff := cmp.Diff(wantVersion, got); diff != "" {
			t.Errorf("version mismatch (-want +got):\n%s", diff)
		}
		if fc.calls != 2 {
			t.Errorf("calls = %d, want 2", fc.calls)
		}
	})

	t.Run("retries transient EOF", func(t *testing.T) {
		fc := &fakeServerVersionClient{
			errs:   []error{eofErr},
			result: wantVersion,
		}
		got, err := GetServerVersion(fc)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if diff := cmp.Diff(wantVersion, got); diff != "" {
			t.Errorf("version mismatch (-want +got):\n%s", diff)
		}
		if fc.calls != 2 {
			t.Errorf("calls = %d, want 2", fc.calls)
		}
	})

	t.Run("fails immediately on non-retryable error", func(t *testing.T) {
		fc := &fakeServerVersionClient{
			errs:   []error{permanentErr},
			result: wantVersion,
		}
		_, err := GetServerVersion(fc)
		if !errors.Is(err, permanentErr) {
			t.Fatalf("got error %v, want %v", err, permanentErr)
		}
		if fc.calls != 1 {
			t.Errorf("calls = %d, want 1", fc.calls)
		}
	})

	t.Run("returns timeout and last error when retries exhausted", func(t *testing.T) {
		fc := &fakeServerVersionClient{
			errs: []error{http2LostErr, http2LostErr, http2LostErr},
		}
		fastBackoff := wait.Backoff{
			Duration: time.Millisecond,
			Factor:   1,
			Steps:    3,
		}
		_, err := getServerVersion(fc, fastBackoff)
		if !errors.Is(err, wait.ErrWaitTimeout) {
			t.Errorf("got error %v, want wait.ErrWaitTimeout", err)
		}
		if !errors.Is(err, http2LostErr) {
			t.Errorf("got error %v, want wrapped %v", err, http2LostErr)
		}
		if fc.calls != 3 {
			t.Errorf("calls = %d, want 3", fc.calls)
		}
	})
}

func TestKindPluralization(t *testing.T) {
	tests := []struct {
		kind string
		want string
	}{
		{
			kind: "Endpoints.v1.core",
			want: "endpoints.v1.core",
		},
		{
			kind: "Gateway.v1beta1.gateway.networking.k8s.io",
			want: "gateways.v1beta1.gateway.networking.k8s.io",
		},
		{
			kind: "Deployment.v1.apps",
			want: "deployments.v1.apps",
		},
	}
	for _, tt := range tests {
		name := fmt.Sprintf("Pluralization of '%s'", tt.kind)
		t.Run(name, func(t *testing.T) {
			gvk, _ := schema.ParseKindArg(tt.kind)
			want, _ := schema.ParseResourceArg(tt.want)
			if got := pluralResource(*gvk); !cmp.Equal(got, *want) {
				t.Errorf("pluralResource(%+v) = %+v, want %+v", *gvk, got, *want)
			}
		})
	}
}
