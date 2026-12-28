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

package common

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/dynamic/fake"
	fakeclientset "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/perf-tests/clusterloader2/pkg/framework"
	measurementutil "k8s.io/perf-tests/clusterloader2/pkg/measurement/util"
	"k8s.io/perf-tests/clusterloader2/pkg/measurement/util/checker"
	"k8s.io/perf-tests/clusterloader2/pkg/util"
)

func TestWaitForControlledPodsGather(t *testing.T) {
	tests := []struct {
		name          string
		statuses      []objectStatus
		wantErrPrefix string
		wantErrors    []string
		noPodStatus   bool
	}{
		{
			name:     "all controllers running",
			statuses: []objectStatus{running, running},
		},
		{
			name:          "failed controller preserves cause",
			statuses:      []objectStatus{failed, running},
			wantErrPrefix: "failed objects statuses:",
			wantErrors:    []string{"test/controller-0: failed to list pods: index unavailable"},
		},
		{
			name:          "failure without pod snapshot preserves cause",
			statuses:      []objectStatus{failed, running},
			wantErrPrefix: "failed objects statuses:",
			wantErrors:    []string{"test/controller-0: failed to list pods: index unavailable"},
			noPodStatus:   true,
		},
		{
			name:          "multiple failures preserve all causes",
			statuses:      []objectStatus{failed, failed},
			wantErrPrefix: "failed objects statuses:",
			wantErrors: []string{
				"test/controller-0: failed to list pods: index unavailable",
				"test/controller-1: failed to list pods: index unavailable",
			},
		},
		{
			name:          "missing checker reports count mismatch",
			statuses:      []objectStatus{running},
			wantErrPrefix: "incorrect objects number: 1/2 ReplicationControllers are running with all pods",
		},
		{
			name:          "timeout takes precedence over failure",
			statuses:      []objectStatus{failed, timeout},
			wantErrPrefix: "1 objects timed out: ReplicationControllers: test/controller-1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scheme := runtime.NewScheme()
			if err := corev1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			gvr := corev1.SchemeGroupVersion.WithResource("replicationcontrollers")
			objects := make([]runtime.Object, 2)
			w := &waitForControlledPodsRunningMeasurement{
				isRunning:  true,
				kind:       "ReplicationController",
				gvr:        gvr,
				selector:   util.NewObjectSelector(),
				objectKeys: sets.NewString(),
				checkerMap: checker.NewMap(),
			}
			// Seed the synchronized cache and completed checkers to exercise gather
			// without starting informers or waiting for real pods.
			for i := range objects {
				obj := &corev1.ReplicationController{
					ObjectMeta: metav1.ObjectMeta{
						Namespace:       "test",
						Name:            fmt.Sprintf("controller-%d", i),
						ResourceVersion: "1",
					},
				}
				objects[i] = obj
				if err := w.updateCacheLocked(nil, obj); err != nil {
					t.Fatal(err)
				}
			}
			client := fake.NewSimpleDynamicClient(scheme, objects...)
			w.clusterFramework = framework.NewFrameworkFromClients(nil, framework.NewMultiDynamicClientFromClients(client))
			var wantFailedPods []failedPod
			for i, status := range tc.statuses {
				key := fmt.Sprintf("test/controller-%d", i)
				o := newObjectChecker(key)
				o.status = status
				if status == failed || status == timeout {
					o.err = fmt.Errorf("%s: failed to list pods: index unavailable", key)
				}
				if (status == failed || status == timeout) && !tc.noPodStatus {
					o.failedPods = &measurementutil.PodsStatus{Info: []*measurementutil.PodInfo{{
						Namespace: "test",
						Name:      fmt.Sprintf("pod-%d", i),
						Hostname:  "node-1",
						Status:    measurementutil.RunningButNotReady,
					}}}
					wantFailedPods = append(wantFailedPods, failedPod{
						Namespace:    "test",
						ControlledBy: key,
						Name:         fmt.Sprintf("pod-%d", i),
						Host:         "node-1",
						Status:       "RunningButNotReady",
					})
				}
				w.checkerMap.Add(key, o)
			}
			failedPods, err := w.gather(2 * checkControlledPodsInterval)
			if tc.wantErrPrefix == "" {
				assert.NoError(t, err)
			} else if assert.Error(t, err) {
				assert.True(t, strings.HasPrefix(err.Error(), tc.wantErrPrefix), "unexpected error: %v", err)
				for _, cause := range tc.wantErrors {
					assert.Contains(t, err.Error(), cause)
				}
			}
			assert.ElementsMatch(t, wantFailedPods, failedPods)
		})
	}
}

func setupStartTestFactories(t *testing.T, crSyncTimeout time.Duration) *sharedControllerRevisionIndexerFactory {
	t.Helper()

	origPodFactory := podIndexerFactory
	origCRFactory := controllerRevisionIndexerFactory

	crFactory := &sharedControllerRevisionIndexerFactory{syncTimeout: crSyncTimeout}
	podIndexerFactory = &sharedPodIndexerFactory{}
	controllerRevisionIndexerFactory = crFactory

	t.Cleanup(func() {
		crFactory.lock.Lock()
		if crFactory.stopCh != nil {
			close(crFactory.stopCh)
			crFactory.stopCh = nil
		}
		crFactory.lock.Unlock()
		podIndexerFactory = origPodFactory
		controllerRevisionIndexerFactory = origCRFactory
	})

	return crFactory
}

func newTestWaitForControlledPodsMeasurement(
	t *testing.T,
	typedClient *fakeclientset.Clientset,
	dynamicClient *fake.FakeDynamicClient,
	apiVersion, kind string,
	checkIfPodsAreUpdated bool,
) *waitForControlledPodsRunningMeasurement {
	t.Helper()

	w := createWaitForControlledPodsRunningMeasurement().(*waitForControlledPodsRunningMeasurement)
	w.apiVersion = apiVersion
	w.kind = kind
	w.checkIfPodsAreUpdated = checkIfPodsAreUpdated
	w.clusterFramework = framework.NewFrameworkFromClients(
		framework.NewMultiClientSetFromClients(typedClient),
		framework.NewMultiDynamicClientFromClients(dynamicClient),
	)

	t.Cleanup(func() {
		w.lock.Lock()
		running := w.isRunning
		w.lock.Unlock()
		if running {
			w.Dispose()
			return
		}
		w.queue.Stop()
	})

	return w
}

func newTestDynamicClient(t *testing.T) *fake.FakeDynamicClient {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	customListKinds := map[schema.GroupVersionResource]string{
		{Group: "example.io", Version: "v1", Resource: "widgets"}: "WidgetList",
	}
	return fake.NewSimpleDynamicClientWithCustomListKinds(scheme, customListKinds)
}

func hasResourceAction(actions []k8stesting.Action, resource string) bool {
	for _, action := range actions {
		if action.GetResource().Resource == resource {
			return true
		}
	}
	return false
}

func TestWaitForControlledPodsStart_KindValidationAndCRGating(t *testing.T) {
	tests := []struct {
		name                  string
		apiVersion            string
		kind                  string
		checkIfPodsAreUpdated bool
		wantErr               bool
		wantCRActions         bool
		wantCRIndexer         bool
	}{
		{
			name:                  "unsupported custom kind fails fast when update check enabled",
			apiVersion:            "example.io/v1",
			kind:                  "Widget",
			checkIfPodsAreUpdated: true,
			wantErr:               true,
			wantCRActions:         false,
			wantCRIndexer:         false,
		},
		{
			name:                  "unsupported custom kind allowed when update check disabled",
			apiVersion:            "example.io/v1",
			kind:                  "Widget",
			checkIfPodsAreUpdated: false,
			wantErr:               false,
			wantCRActions:         false,
			wantCRIndexer:         false,
		},
		{
			name:                  "deployment does not watch controllerrevisions",
			apiVersion:            "apps/v1",
			kind:                  "Deployment",
			checkIfPodsAreUpdated: true,
			wantErr:               false,
			wantCRActions:         false,
			wantCRIndexer:         false,
		},
		{
			name:                  "daemonset with update check disabled does not watch controllerrevisions",
			apiVersion:            "apps/v1",
			kind:                  "DaemonSet",
			checkIfPodsAreUpdated: false,
			wantErr:               false,
			wantCRActions:         false,
			wantCRIndexer:         false,
		},
		{
			name:                  "daemonset with update check enabled watches controllerrevisions",
			apiVersion:            "apps/v1",
			kind:                  "DaemonSet",
			checkIfPodsAreUpdated: true,
			wantErr:               false,
			wantCRActions:         true,
			wantCRIndexer:         true,
		},
		{
			name:                  "statefulset with update check enabled watches controllerrevisions",
			apiVersion:            "apps/v1",
			kind:                  "StatefulSet",
			checkIfPodsAreUpdated: true,
			wantErr:               false,
			wantCRActions:         true,
			wantCRIndexer:         true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupStartTestFactories(t, 5*time.Second)
			typedClient := fakeclientset.NewSimpleClientset()
			dynamicClient := newTestDynamicClient(t)
			w := newTestWaitForControlledPodsMeasurement(
				t,
				typedClient,
				dynamicClient,
				tc.apiVersion,
				tc.kind,
				tc.checkIfPodsAreUpdated,
			)

			err := w.start()
			if tc.wantErr {
				assert.Error(t, err)
				assert.False(t, w.isRunning)
			} else {
				assert.NoError(t, err)
				assert.True(t, w.isRunning)
			}

			assert.Equal(t, tc.wantCRActions, hasResourceAction(typedClient.Actions(), "controllerrevisions"))
			assert.Equal(t, tc.wantCRIndexer, w.crIndexer != nil)
		})
	}
}

func TestWaitForControlledPodsStart_ControllerRevisionSyncFailureNotCached(t *testing.T) {
	crFactory := setupStartTestFactories(t, 50*time.Millisecond)
	typedClient := fakeclientset.NewSimpleClientset()
	var denyCR atomic.Bool
	denyCR.Store(true)
	typedClient.PrependReactor("*", "controllerrevisions", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if denyCR.Load() {
			return true, nil, apierrors.NewForbidden(
				appsv1.Resource("controllerrevisions"),
				"",
				fmt.Errorf("controllerrevisions access denied"),
			)
		}
		return false, nil, nil
	})

	dynamicClient := newTestDynamicClient(t)
	w := newTestWaitForControlledPodsMeasurement(t, typedClient, dynamicClient, "apps/v1", "DaemonSet", true)

	err := w.start()
	assert.Error(t, err)
	assert.False(t, w.isRunning)
	assert.Nil(t, w.crIndexer)
	assert.Nil(t, crFactory.crIndexer)

	denyCR.Store(false)
	crFactory.syncTimeout = 5 * time.Second
	err = w.start()
	assert.NoError(t, err)
	assert.True(t, w.isRunning)
	assert.NotNil(t, w.crIndexer)
	assert.NotNil(t, crFactory.crIndexer)
}

func TestWaitForControlledPodsStart_DynamicInformerSyncFailureUnwindsState(t *testing.T) {
	setupStartTestFactories(t, 5*time.Second)
	typedClient := fakeclientset.NewSimpleClientset()
	dynamicClient := newTestDynamicClient(t)
	var denyDeployments atomic.Bool
	denyDeployments.Store(true)
	dynamicClient.PrependReactor("*", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if denyDeployments.Load() {
			return true, nil, apierrors.NewForbidden(
				appsv1.Resource("deployments"),
				"",
				fmt.Errorf("deployments access denied"),
			)
		}
		return false, nil, nil
	})

	w := newTestWaitForControlledPodsMeasurement(t, typedClient, dynamicClient, "apps/v1", "Deployment", true)
	w.informerSyncTimeout = 50 * time.Millisecond

	err := w.start()
	assert.Error(t, err)
	assert.False(t, w.isRunning)
	assert.Nil(t, w.stopCh)

	denyDeployments.Store(false)
	w.informerSyncTimeout = 5 * time.Second
	err = w.start()
	assert.NoError(t, err)
	assert.True(t, w.isRunning)
	assert.NotNil(t, w.stopCh)
}
