/*
Copyright 2018 The Kubernetes Authors.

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

package runtimeobjects_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	apps "k8s.io/api/apps/v1"
	batch "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/kubernetes/scheme"
	measurementutil "k8s.io/perf-tests/clusterloader2/pkg/measurement/util"
	"k8s.io/perf-tests/clusterloader2/pkg/measurement/util/runtimeobjects"
)

var (
	controllerName         = "foobar"
	testNamespace          = "test-namespace"
	defaultResourceVersion = "1"
	defaultReplicas        = int32(10)
	daemonsetReplicas      = int32(1)

	daemonsetReplicasNoAffinity            = int32(4)
	daemonsetReplicasNoAffinityTolerateAll = int32(5)
)

var (
	simpleLabel   = map[string]string{"foo": "bar"}
	affinityLabel = map[string]string{"foo": "bar", "affinity": "true"}
	image         = "gcr.io/some-project/some-image"
)

var node1 = corev1.Node{
	ObjectMeta: metav1.ObjectMeta{
		Name:   "node1",
		Labels: simpleLabel,
	},
}

var node2 = corev1.Node{
	ObjectMeta: metav1.ObjectMeta{
		Name:   "node2",
		Labels: affinityLabel,
	},
}

var node3 = corev1.Node{
	ObjectMeta: metav1.ObjectMeta{
		Name:   "node3",
		Labels: simpleLabel,
	},
	Spec: v1.NodeSpec{
		Unschedulable: true,
		Taints: []v1.Taint{
			{
				Key:    v1.TaintNodeUnschedulable,
				Effect: v1.TaintEffectNoSchedule,
			},
		},
	},
}

var node4 = corev1.Node{
	ObjectMeta: metav1.ObjectMeta{
		Name:   "node4",
		Labels: simpleLabel,
	},
	Spec: v1.NodeSpec{
		Taints: []v1.Taint{
			{
				Key:    "something1",
				Effect: v1.TaintEffectNoSchedule,
			},
		},
	},
}

var node5 = corev1.Node{
	ObjectMeta: metav1.ObjectMeta{
		Name:   "node5",
		Labels: simpleLabel,
	},
	Spec: v1.NodeSpec{
		Taints: []v1.Taint{
			{
				Key:    "something2",
				Effect: v1.TaintEffectPreferNoSchedule,
			},
		},
	},
}

var affinity = &corev1.Affinity{
	NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						{
							Key:      "affinity",
							Operator: v1.NodeSelectorOpIn,
							Values:   []string{"ok", "true"},
						},
					},
				},
			},
		},
	},
}

var replicationcontroller = &corev1.ReplicationController{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: corev1.ReplicationControllerSpec{
		Replicas: &defaultReplicas,
		Selector: simpleLabel,
		Template: &v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", nil, nil),
		},
	},
}

var replicaset = &apps.ReplicaSet{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.ReplicaSetSpec{
		Replicas: &defaultReplicas,
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", nil, nil),
		},
	},
}

var deployment = &apps.Deployment{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.DeploymentSpec{
		Replicas: &defaultReplicas,
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", nil, nil),
		},
	},
}

var daemonset = &apps.DaemonSet{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", simpleLabel, affinity),
		},
	},
}

var daemonsetNoAffinity = &apps.DaemonSet{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", simpleLabel, nil),
		},
	},
}

var daemonsetNoAffinityTolerateAll = &apps.DaemonSet{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: func() v1.PodSpec {
				podSpec := resourcePodSpec("", "50M", "0.5", simpleLabel, nil)
				podSpec.Tolerations = []v1.Toleration{
					{
						Effect: v1.TaintEffectNoSchedule,
					},
				}
				return podSpec
			}(),
		},
	},
}

var daemonsetNoNodeSelector = &apps.DaemonSet{
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: apps.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", nil, nil),
		},
	},
}

var job = &batch.Job{
	TypeMeta: metav1.TypeMeta{Kind: "Job"},
	ObjectMeta: metav1.ObjectMeta{
		Name:            controllerName,
		Namespace:       testNamespace,
		ResourceVersion: defaultResourceVersion,
	},
	Spec: batch.JobSpec{
		Parallelism: &defaultReplicas,
		Selector: &metav1.LabelSelector{
			MatchLabels: simpleLabel,
		},
		Template: v1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels: simpleLabel,
			},
			Spec: resourcePodSpec("", "50M", "0.5", nil, nil),
		},
	},
}

func resourcePodSpec(nodeName, memory, cpu string, nodeSelector map[string]string, affinity *v1.Affinity) v1.PodSpec {
	return v1.PodSpec{
		NodeName: nodeName,
		Containers: []v1.Container{{
			Resources: v1.ResourceRequirements{
				Requests: allocatableResources(memory, cpu),
			},
			Image: image,
			Env: []v1.EnvVar{
				{
					Name:  "env1",
					Value: "val1",
				},
			},
		}},
		NodeSelector: nodeSelector,
		Affinity:     affinity,
		Tolerations: []v1.Toleration{
			{
				Key:    "default-toleration",
				Value:  "default-value",
				Effect: v1.TaintEffectNoSchedule,
			},
		},
	}
}

func allocatableResources(memory, cpu string) v1.ResourceList {
	return v1.ResourceList{
		v1.ResourceMemory: resource.MustParse(memory),
		v1.ResourceCPU:    resource.MustParse(cpu),
		v1.ResourcePods:   resource.MustParse("100"),
	}
}

func TestGetResourceVersionFromRuntimeObject(t *testing.T) {
	objects := []runtime.Object{
		replicationcontroller,
		replicaset,
		deployment,
		job,
		daemonset,
	}
	for _, obj := range objects {
		unstructured := &unstructured.Unstructured{}
		if err := scheme.Scheme.Convert(obj, unstructured, nil); err != nil {
			t.Fatalf("error converting controller to unstructured: %v", err)
		}
		rv, err := runtimeobjects.GetResourceVersionFromRuntimeObject(unstructured)
		if err != nil {
			t.Fatalf("get resource version from runtime object failed: %v", err)
		}

		if defaultResourceVersion != fmt.Sprint(rv) {
			t.Fatalf("Unexpected resource version from runtime object, expected: %s, actual: %v", defaultResourceVersion, rv)
		}
	}
}

func TestGetSpecFromRuntimeObject(t *testing.T) {
	objects := []runtime.Object{
		replicationcontroller,
		replicaset,
		deployment,
		job,
		daemonset,
	}
	expected := []interface{}{
		replicationcontroller.Spec,
		replicaset.Spec,
		deployment.Spec,
		job.Spec,
		daemonset.Spec,
	}
	for i, obj := range objects {
		unstructured := &unstructured.Unstructured{}
		if err := scheme.Scheme.Convert(obj, unstructured, nil); err != nil {
			t.Fatalf("error converting controller to unstructured: %v", err)
		}
		spec, err := runtimeobjects.GetSpecFromRuntimeObject(unstructured)
		if err != nil {
			t.Fatalf("get spec from runtime object failed: %v", err)
		}
		target, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&expected[i])
		if err != nil {
			t.Fatalf("error converting target spec to unstructured: %v", err)
		}

		if !reflect.DeepEqual(target, spec) {
			t.Fatalf("Unexpected spec from runtime object, expected: %v, actual: %v", expected[i], spec)
		}
	}
}

type fakeControllerHistory struct {
	replicaSets map[types.UID]*apps.ReplicaSet
	revisions   map[types.UID][]*apps.ControllerRevision
}

func (f *fakeControllerHistory) ReplicaSetByUID(uid types.UID) (*apps.ReplicaSet, bool, error) {
	rs, ok := f.replicaSets[uid]
	return rs, ok, nil
}

func (f *fakeControllerHistory) ControllerRevisionsControlledBy(uid types.UID) ([]*apps.ControllerRevision, error) {
	return f.revisions[uid], nil
}

func toUnstructuredViaJSON(t *testing.T, obj runtime.Object) *unstructured.Unstructured {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("json.Marshal(%T) error: %v", obj, err)
	}
	u := &unstructured.Unstructured{}
	if err := u.UnmarshalJSON(raw); err != nil {
		t.Fatalf("UnmarshalJSON(%T) error: %v", obj, err)
	}
	return u
}

func controllerRevisionPatch(t *testing.T, template v1.PodTemplateSpec) []byte {
	t.Helper()
	rawTemplate, err := json.Marshal(template)
	if err != nil {
		t.Fatalf("json.Marshal(template) error: %v", err)
	}
	var tmplMap map[string]any
	if err := json.Unmarshal(rawTemplate, &tmplMap); err != nil {
		t.Fatalf("json.Unmarshal(template) error: %v", err)
	}
	tmplMap["$patch"] = "replace"
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{"template": tmplMap},
	})
	if err != nil {
		t.Fatalf("json.Marshal(patch) error: %v", err)
	}
	return patch
}

func TestGetIsPodUpdatedPredicateFromRuntimeObject(t *testing.T) {
	templateWithProbe := v1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: simpleLabel},
		Spec:       resourcePodSpec("", "50M", "0.5", nil, nil),
	}
	templateWithProbe.Spec.Containers[0].ReadinessProbe = &v1.Probe{
		ProbeHandler: v1.ProbeHandler{
			HTTPGet: &v1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt32(8080)},
		},
	}
	oldTemplate := *templateWithProbe.DeepCopy()
	oldTemplate.Spec.Containers[0].Image = image + "-old"

	// Admission-mutated pod with extra tolerations, volumes, and sidecar container.
	admittedPodSpec := *templateWithProbe.Spec.DeepCopy()
	admittedPodSpec.Tolerations = append(admittedPodSpec.Tolerations, v1.Toleration{
		Key:    corev1.TaintNodeNotReady,
		Effect: corev1.TaintEffectNoExecute,
	})
	admittedPodSpec.Volumes = append(admittedPodSpec.Volumes, v1.Volume{Name: "kube-api-access-abc"})
	admittedPodSpec.Containers = append(admittedPodSpec.Containers, v1.Container{Name: "sidecar", Image: "sidecar:latest"})

	t.Run("deployment", func(t *testing.T) {
		deploy := deployment.DeepCopy()
		deploy.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
		deploy.UID = "deploy-uid-1"
		deploy.Spec.Template = templateWithProbe

		newTemplateWithHash := *templateWithProbe.DeepCopy()
		newTemplateWithHash.Labels = map[string]string{"foo": "bar", apps.DefaultDeploymentUniqueLabelKey: "newhash"}
		newRS := &apps.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "deploy-newhash",
				Namespace:       testNamespace,
				UID:             "rs-new-uid",
				ResourceVersion: "1",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(deploy, apps.SchemeGroupVersion.WithKind("Deployment"))},
			},
			Spec: apps.ReplicaSetSpec{Template: newTemplateWithHash},
		}

		oldTemplateWithHash := *oldTemplate.DeepCopy()
		oldTemplateWithHash.Labels = map[string]string{"foo": "bar", apps.DefaultDeploymentUniqueLabelKey: "oldhash"}
		oldRS := &apps.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "deploy-oldhash",
				Namespace:       testNamespace,
				UID:             "rs-old-uid",
				ResourceVersion: "1",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(deploy, apps.SchemeGroupVersion.WithKind("Deployment"))},
			},
			Spec: apps.ReplicaSetSpec{Template: oldTemplateWithHash},
		}

		otherDeploy := deploy.DeepCopy()
		otherDeploy.UID = "deploy-uid-other"
		foreignRS := newRS.DeepCopy()
		foreignRS.UID = "rs-foreign-uid"
		foreignRS.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(otherDeploy, apps.SchemeGroupVersion.WithKind("Deployment"))}

		history := &fakeControllerHistory{
			replicaSets: map[types.UID]*apps.ReplicaSet{
				newRS.UID:     newRS,
				oldRS.UID:     oldRS,
				foreignRS.UID: foreignRS,
			},
		}

		pred, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, deploy), history)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		newPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "pod-new",
				Namespace:       testNamespace,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(newRS, apps.SchemeGroupVersion.WithKind("ReplicaSet"))},
			},
			Spec: admittedPodSpec,
		}
		if err := pred(newPod); err != nil {
			t.Errorf("expected pod owned by matching ReplicaSet to be updated, got: %v", err)
		}

		oldPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "pod-old",
				Namespace:       testNamespace,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(oldRS, apps.SchemeGroupVersion.WithKind("ReplicaSet"))},
			},
			Spec: oldTemplate.Spec,
		}
		if err := pred(oldPod); err == nil {
			t.Errorf("expected pod owned by old ReplicaSet to fail update check")
		}

		foreignPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "pod-foreign",
				Namespace:       testNamespace,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(foreignRS, apps.SchemeGroupVersion.WithKind("ReplicaSet"))},
			},
			Spec: admittedPodSpec,
		}
		if err := pred(foreignPod); err == nil {
			t.Errorf("expected pod owned by another Deployment's ReplicaSet to fail update check")
		}

		missingRSPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "pod-missing-rs",
				Namespace: testNamespace,
				OwnerReferences: []metav1.OwnerReference{{
					Kind:       "ReplicaSet",
					Name:       "missing-rs",
					UID:        "missing-uid",
					Controller: new(true),
				}},
			},
		}
		if err := pred(missingRSPod); err == nil {
			t.Errorf("expected pod whose ReplicaSet is not cached to fail update check")
		}
	})

	t.Run("statefulset", func(t *testing.T) {
		sts := &apps.StatefulSet{
			TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "StatefulSet"},
			ObjectMeta: metav1.ObjectMeta{
				Name:      controllerName,
				Namespace: testNamespace,
				UID:       "sts-uid-1",
			},
			Spec: apps.StatefulSetSpec{Template: templateWithProbe},
		}
		newRev := &apps.ControllerRevision{
			ObjectMeta: metav1.ObjectMeta{
				Name:            controllerName + "-newrev",
				Namespace:       testNamespace,
				UID:             "sts-rev-new",
				ResourceVersion: "1",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(sts, apps.SchemeGroupVersion.WithKind("StatefulSet"))},
			},
			Data:     runtime.RawExtension{Raw: controllerRevisionPatch(t, templateWithProbe)},
			Revision: 2,
		}
		oldRev := &apps.ControllerRevision{
			ObjectMeta: metav1.ObjectMeta{
				Name:            controllerName + "-oldrev",
				Namespace:       testNamespace,
				UID:             "sts-rev-old",
				ResourceVersion: "1",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(sts, apps.SchemeGroupVersion.WithKind("StatefulSet"))},
			},
			Data:     runtime.RawExtension{Raw: controllerRevisionPatch(t, oldTemplate)},
			Revision: 1,
		}
		history := &fakeControllerHistory{
			revisions: map[types.UID][]*apps.ControllerRevision{sts.UID: {oldRev, newRev}},
		}

		pred, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, sts), history)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		updatedPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      controllerName + "-0",
				Namespace: testNamespace,
				Labels:    map[string]string{apps.StatefulSetRevisionLabel: newRev.Name},
			},
			Spec: admittedPodSpec,
		}
		if err := pred(updatedPod); err != nil {
			t.Errorf("expected StatefulSet pod at current revision to be updated, got: %v", err)
		}

		oldPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      controllerName + "-1",
				Namespace: testNamespace,
				Labels:    map[string]string{apps.StatefulSetRevisionLabel: oldRev.Name},
			},
		}
		if err := pred(oldPod); err == nil {
			t.Errorf("expected StatefulSet pod at old revision to fail update check")
		}

		unlabeledPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: controllerName + "-2", Namespace: testNamespace}}
		if err := pred(unlabeledPod); err == nil {
			t.Errorf("expected StatefulSet pod without revision label to fail update check")
		}
	})

	t.Run("daemonset", func(t *testing.T) {
		ds := daemonset.DeepCopy()
		ds.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DaemonSet"}
		ds.UID = "ds-uid-1"
		ds.Spec.Template = templateWithProbe

		newRev := &apps.ControllerRevision{
			ObjectMeta: metav1.ObjectMeta{
				Name:            controllerName + "-newhash",
				Namespace:       testNamespace,
				UID:             "ds-rev-new",
				ResourceVersion: "1",
				Labels:          map[string]string{apps.DefaultDaemonSetUniqueLabelKey: "newhash"},
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ds, apps.SchemeGroupVersion.WithKind("DaemonSet"))},
			},
			Data:     runtime.RawExtension{Raw: controllerRevisionPatch(t, templateWithProbe)},
			Revision: 2,
		}
		oldRev := &apps.ControllerRevision{
			ObjectMeta: metav1.ObjectMeta{
				Name:            controllerName + "-oldhash",
				Namespace:       testNamespace,
				UID:             "ds-rev-old",
				ResourceVersion: "1",
				Labels:          map[string]string{apps.DefaultDaemonSetUniqueLabelKey: "oldhash"},
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ds, apps.SchemeGroupVersion.WithKind("DaemonSet"))},
			},
			Data:     runtime.RawExtension{Raw: controllerRevisionPatch(t, oldTemplate)},
			Revision: 1,
		}
		history := &fakeControllerHistory{
			revisions: map[types.UID][]*apps.ControllerRevision{ds.UID: {oldRev, newRev}},
		}

		pred, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, ds), history)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		updatedPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "ds-pod-new",
				Namespace: testNamespace,
				Labels:    map[string]string{apps.DefaultDaemonSetUniqueLabelKey: "newhash"},
			},
			Spec: admittedPodSpec,
		}
		if err := pred(updatedPod); err != nil {
			t.Errorf("expected DaemonSet pod at current revision hash to be updated, got: %v", err)
		}

		oldPod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "ds-pod-old",
				Namespace: testNamespace,
				Labels:    map[string]string{apps.DefaultDaemonSetUniqueLabelKey: "oldhash"},
			},
		}
		if err := pred(oldPod); err == nil {
			t.Errorf("expected DaemonSet pod at old revision hash to fail update check")
		}
	})

	t.Run("non-rolling controllers return nil predicate", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			obj  runtime.Object
		}{
			{"job", func() runtime.Object {
				j := job.DeepCopy()
				j.TypeMeta = metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"}
				return j
			}()},
			{"replicationcontroller", func() runtime.Object {
				rc := replicationcontroller.DeepCopy()
				rc.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "ReplicationController"}
				return rc
			}()},
			{"replicaset", func() runtime.Object {
				rs := replicaset.DeepCopy()
				rs.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "ReplicaSet"}
				return rs
			}()},
		} {
			t.Run(tc.name, func(t *testing.T) {
				pred, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, tc.obj), nil)
				if err != nil {
					t.Fatalf("unexpected error for %s: %v", tc.name, err)
				}
				if pred != nil {
					t.Errorf("expected nil predicate for %s, got non-nil", tc.name)
				}
			})
		}
	})

	t.Run("unsupported kind and missing history return error", func(t *testing.T) {
		podObj := &corev1.Pod{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"}}
		if _, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, podObj), nil); err == nil {
			t.Errorf("expected error for unsupported kind Pod")
		}

		deploy := deployment.DeepCopy()
		deploy.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
		if _, err := runtimeobjects.GetIsPodUpdatedPredicateFromRuntimeObject(toUnstructuredViaJSON(t, deploy), nil); err == nil {
			t.Errorf("expected error when history lookup is nil for Deployment")
		}
	})
}

func TestValidatePodUpdateCheckKindAndRevisionHistory(t *testing.T) {
	tests := []struct {
		kind             string
		wantErr          bool
		wantNeedsHistory bool
	}{
		{kind: "Deployment"},
		{kind: "StatefulSet", wantNeedsHistory: true},
		{kind: "DaemonSet", wantNeedsHistory: true},
		{kind: "Job"},
		{kind: "ReplicationController"},
		{kind: "ReplicaSet"},
		{kind: "Pod", wantErr: true},
		{kind: "Widget", wantErr: true},
		{kind: "", wantErr: true},
	}

	for _, tc := range tests {
		err := runtimeobjects.ValidatePodUpdateCheckKind(tc.kind)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidatePodUpdateCheckKind(%q) error = %v, wantErr %v", tc.kind, err, tc.wantErr)
		}
		if got := runtimeobjects.NeedsControllerRevisionHistory(tc.kind); got != tc.wantNeedsHistory {
			t.Errorf("NeedsControllerRevisionHistory(%q) = %v, want %v", tc.kind, got, tc.wantNeedsHistory)
		}
	}
}

func TestGetReplicasFromRuntimeObject(t *testing.T) {
	measurementutil.NodeIndexerFactory = &measurementutil.SharedNodeIndexerFactory{}
	defer func() { measurementutil.NodeIndexerFactory = &measurementutil.SharedNodeIndexerFactory{} }()

	objects := []runtime.Object{
		replicationcontroller,
		replicaset,
		deployment,
		job,
		daemonset,
		daemonsetNoAffinity,
		daemonsetNoAffinityTolerateAll,
		daemonsetNoNodeSelector,
	}
	expected := []int32{
		defaultReplicas,
		defaultReplicas,
		defaultReplicas,
		defaultReplicas,
		daemonsetReplicas,
		daemonsetReplicasNoAffinity,
		daemonsetReplicasNoAffinityTolerateAll,
		daemonsetReplicasNoAffinity,
	}

	fakeClient := fake.NewSimpleClientset(&node1, &node2, &node3, &node4, &node5)
	for i, obj := range objects {
		unstructured := &unstructured.Unstructured{}
		if err := scheme.Scheme.Convert(obj, unstructured, nil); err != nil {
			t.Fatalf("error converting controller to unstructured: %v", err)
		}
		replicasWatcher, err := runtimeobjects.GetReplicasFromRuntimeObject(fakeClient, unstructured)
		if err != nil {
			t.Fatalf("get replicas from runtime object failed: %v", err)
		}

		replicas, err := runtimeobjects.GetReplicasOnce(replicasWatcher)
		if err != nil {
			t.Fatalf("got unexpected error while getting number of replicas: %v", err)
		}

		if int(expected[i]) != replicas {
			t.Fatalf("unexpected replicas from runtime object, expected: %d, actual: %d", expected[i], replicas)
		}
	}
}

func TestGetReplicasFromRuntimeObject_DaemonSetTolerations(t *testing.T) {
	measurementutil.NodeIndexerFactory = &measurementutil.SharedNodeIndexerFactory{}
	defer func() { measurementutil.NodeIndexerFactory = &measurementutil.SharedNodeIndexerFactory{} }()

	unreachableNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "node-unreachable",
			Labels: simpleLabel,
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    corev1.TaintNodeUnreachable,
					Effect: corev1.TaintEffectNoExecute,
				},
			},
		},
	}

	notReadyNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "node-not-ready",
			Labels: simpleLabel,
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    corev1.TaintNodeNotReady,
					Effect: corev1.TaintEffectNoExecute,
				},
			},
		},
	}

	customTaintedNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "node-custom-taint",
			Labels: simpleLabel,
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{
					Key:    "custom-taint",
					Effect: corev1.TaintEffectNoSchedule,
				},
			},
		},
	}

	fakeClient := fake.NewSimpleClientset(unreachableNode, notReadyNode, customTaintedNode)

	unstructuredObj := &unstructured.Unstructured{}
	if err := scheme.Scheme.Convert(daemonsetNoAffinity, unstructuredObj, nil); err != nil {
		t.Fatalf("error converting daemonset to unstructured: %v", err)
	}

	replicasWatcher, err := runtimeobjects.GetReplicasFromRuntimeObject(fakeClient, unstructuredObj)
	if err != nil {
		t.Fatalf("get replicas from runtime object failed: %v", err)
	}

	replicas, err := runtimeobjects.GetReplicasOnce(replicasWatcher)
	if err != nil {
		t.Fatalf("unexpected error while getting replicas: %v", err)
	}

	// unreachableNode and notReadyNode are tolerated by default DaemonSet tolerations; customTaintedNode is not.
	expectedReplicas := 2
	if replicas != expectedReplicas {
		t.Fatalf("unexpected replicas count, expected: %d, actual: %d", expectedReplicas, replicas)
	}
}
