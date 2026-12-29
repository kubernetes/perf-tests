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

package runtimeobjects

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"

	goerrors "github.com/go-errors/errors"
	gocmp "github.com/google/go-cmp/cmp"
	appsv1 "k8s.io/api/apps/v1"
	batch "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	clientset "k8s.io/client-go/kubernetes"
	corev1helpers "k8s.io/component-helpers/scheduling/corev1"
	"k8s.io/perf-tests/clusterloader2/pkg/framework/client"
)

// ListRuntimeObjectsForKind returns objects of given gvr that satisfy given labelSelector and fieldSelector.
func ListRuntimeObjectsForKind(d dynamic.Interface, gvr schema.GroupVersionResource, labelSelector, fieldSelector string) ([]runtime.Object, error) {
	var runtimeObjectsList []runtime.Object
	var listFunc func() error
	listOpts := metav1.ListOptions{
		LabelSelector: labelSelector,
		FieldSelector: fieldSelector,
	}
	listFunc = func() error {
		list, err := d.Resource(gvr).List(context.TODO(), listOpts)
		if err != nil {
			return err
		}
		runtimeObjectsList = make([]runtime.Object, len(list.Items))
		for i := range list.Items {
			runtimeObjectsList[i] = &list.Items[i]
		}
		return nil
	}

	if err := client.RetryWithExponentialBackOff(client.RetryFunction(listFunc)); err != nil {
		return nil, err
	}
	return runtimeObjectsList, nil
}

// GetResourceVersionFromRuntimeObject returns resource version of given runtime object.
func GetResourceVersionFromRuntimeObject(obj runtime.Object) (uint64, error) {
	accessor, err := meta.Accessor(obj)
	if err != nil {
		return 0, fmt.Errorf("accessor error: %v", err)
	}
	version := accessor.GetResourceVersion()
	if len(version) == 0 {
		return 0, nil
	}
	return strconv.ParseUint(version, 10, 64)
}

// ControllerHistoryLookup provides access to ReplicaSets and ControllerRevisions
// owned by workload controllers.
type ControllerHistoryLookup interface {
	ReplicaSetByUID(uid types.UID) (*appsv1.ReplicaSet, bool, error)
	ControllerRevisionsControlledBy(uid types.UID) ([]*appsv1.ControllerRevision, error)
}

// ValidatePodUpdateCheckKind validates that kind is supported when
// checkIfPodsAreUpdated is enabled.
func ValidatePodUpdateCheckKind(kind string) error {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet", "Job", "ReplicationController", "ReplicaSet":
		return nil
	default:
		return goerrors.Errorf("unsupported kind %q when getting updated pod predicate; set checkIfPodsAreUpdated=false for custom controllers", kind)
	}
}

// NeedsControllerRevisionHistory reports whether pod update checks for kind
// require watching apps/v1 ControllerRevisions.
func NeedsControllerRevisionHistory(kind string) bool {
	switch kind {
	case "StatefulSet", "DaemonSet":
		return true
	default:
		return false
	}
}

// GetIsPodUpdatedPredicateFromRuntimeObject returns a predicate checking whether
// a pod matches the controller's current template, or nil for non-rolling
// controllers (Job, ReplicationController, standalone ReplicaSet) where
// checkIfPodsAreUpdated checks pod readiness without template comparison.
func GetIsPodUpdatedPredicateFromRuntimeObject(obj runtime.Object, history ControllerHistoryLookup) (func(*corev1.Pod) error, error) {
	unstructuredObj, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return nil, goerrors.Errorf("unsupported kind when getting updated pod predicate: %v", obj)
	}

	kind := unstructuredObj.GetKind()
	if err := ValidatePodUpdateCheckKind(kind); err != nil {
		return nil, err
	}

	switch kind {
	case "Deployment":
		return deploymentPodUpdatedPredicate(unstructuredObj, history)
	case "StatefulSet":
		return controllerRevisionPodUpdatedPredicate(unstructuredObj, history, appsv1.StatefulSetRevisionLabel, func(rev *appsv1.ControllerRevision) string {
			return rev.Name
		})
	case "DaemonSet":
		return controllerRevisionPodUpdatedPredicate(unstructuredObj, history, appsv1.DefaultDaemonSetUniqueLabelKey, daemonSetRevisionHash)
	case "Job", "ReplicationController", "ReplicaSet":
		// Job pod templates are immutable; ReplicationController and standalone
		// ReplicaSet do not roll existing pods on template updates, so
		// checkIfPodsAreUpdated=true treats their owned pods as readiness-only.
		return nil, nil
	default:
		return nil, goerrors.Errorf("unhandled kind %q when getting updated pod predicate", kind)
	}
}

// Auxiliary error type for lazy evaluation of gocmp.Diff which is known to be
// computationally expensive.
type lazyTemplateDiffError struct {
	want corev1.PodTemplateSpec
	got  corev1.PodTemplateSpec
}

func (e *lazyTemplateDiffError) Error() string {
	return fmt.Sprintf("Not matching templates, diff: %v", gocmp.Diff(e.want, e.got))
}

type revisionCacheKey struct {
	uid types.UID
	rv  string
}

func podTemplateFromUnstructured(obj *unstructured.Unstructured) (corev1.PodTemplateSpec, error) {
	templateMap, ok, err := unstructured.NestedMap(obj.UnstructuredContent(), "spec", "template")
	if err != nil {
		return corev1.PodTemplateSpec{}, goerrors.Errorf("failed to get pod template: %v", err)
	}
	if !ok {
		return corev1.PodTemplateSpec{}, goerrors.Errorf("spec.template is not set in object %v", obj.UnstructuredContent())
	}

	var template corev1.PodTemplateSpec
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(templateMap, &template); err != nil {
		return corev1.PodTemplateSpec{}, goerrors.Errorf("failed to parse spec.template as v1.PodTemplateSpec: %v", err)
	}
	return template, nil
}

func stripDeploymentHash(t corev1.PodTemplateSpec) corev1.PodTemplateSpec {
	tCopy := *t.DeepCopy()
	delete(tCopy.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	return tCopy
}

func deploymentPodUpdatedPredicate(obj *unstructured.Unstructured, history ControllerHistoryLookup) (func(*corev1.Pod) error, error) {
	if history == nil {
		return nil, goerrors.Errorf("controller history lookup is required for Deployment")
	}
	template, err := podTemplateFromUnstructured(obj)
	if err != nil {
		return nil, err
	}
	wantTemplate := stripDeploymentHash(template)
	deployUID := obj.GetUID()

	cache := make(map[revisionCacheKey]error)
	var mu sync.Mutex

	return func(pod *corev1.Pod) error {
		owner := metav1.GetControllerOf(pod)
		if owner == nil || owner.Kind != "ReplicaSet" {
			return fmt.Errorf("pod %s/%s is not controlled by a ReplicaSet", pod.Namespace, pod.Name)
		}

		rs, exists, err := history.ReplicaSetByUID(owner.UID)
		if err != nil {
			return fmt.Errorf("failed to look up ReplicaSet %s: %w", owner.Name, err)
		}
		if !exists {
			return fmt.Errorf("owner ReplicaSet %s (%s) not found in cache", owner.Name, owner.UID)
		}

		rsOwner := metav1.GetControllerOf(rs)
		if rsOwner == nil || rsOwner.UID != deployUID {
			return fmt.Errorf("ReplicaSet %s/%s is not controlled by Deployment %s/%s", rs.Namespace, rs.Name, obj.GetNamespace(), obj.GetName())
		}

		key := revisionCacheKey{uid: rs.UID, rv: rs.ResourceVersion}
		mu.Lock()
		if cachedErr, ok := cache[key]; ok {
			mu.Unlock()
			return cachedErr
		}
		mu.Unlock()

		gotTemplate := stripDeploymentHash(rs.Spec.Template)
		var matchErr error
		if !equality.Semantic.DeepEqual(gotTemplate, wantTemplate) {
			matchErr = &lazyTemplateDiffError{want: wantTemplate, got: gotTemplate}
		}

		mu.Lock()
		cache[key] = matchErr
		mu.Unlock()
		return matchErr
	}, nil
}

func daemonSetRevisionHash(rev *appsv1.ControllerRevision) string {
	if hash := rev.Labels[appsv1.DefaultDaemonSetUniqueLabelKey]; hash != "" {
		return hash
	}
	return rev.Name
}

func podTemplateFromControllerRevision(rev *appsv1.ControllerRevision) (corev1.PodTemplateSpec, error) {
	if len(rev.Data.Raw) == 0 {
		return corev1.PodTemplateSpec{}, fmt.Errorf("ControllerRevision %s/%s has empty data", rev.Namespace, rev.Name)
	}
	var patch struct {
		Spec struct {
			Template corev1.PodTemplateSpec `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(rev.Data.Raw, &patch); err != nil {
		return corev1.PodTemplateSpec{}, err
	}
	return patch.Spec.Template, nil
}

func controllerRevisionPodUpdatedPredicate(
	obj *unstructured.Unstructured,
	history ControllerHistoryLookup,
	podLabelKey string,
	revisionHash func(*appsv1.ControllerRevision) string,
) (func(*corev1.Pod) error, error) {
	if history == nil {
		return nil, goerrors.Errorf("controller history lookup is required for %s", obj.GetKind())
	}
	template, err := podTemplateFromUnstructured(obj)
	if err != nil {
		return nil, err
	}
	ownerUID := obj.GetUID()

	cache := make(map[revisionCacheKey]error)
	var mu sync.Mutex

	return func(pod *corev1.Pod) error {
		podHash := pod.Labels[podLabelKey]
		if podHash == "" {
			return fmt.Errorf("pod %s/%s is missing revision label %q", pod.Namespace, pod.Name, podLabelKey)
		}

		revs, err := history.ControllerRevisionsControlledBy(ownerUID)
		if err != nil {
			return fmt.Errorf("failed to list ControllerRevisions for %s %s/%s: %w", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
		}

		var rev *appsv1.ControllerRevision
		for _, candidate := range revs {
			if revisionHash(candidate) == podHash {
				rev = candidate
				break
			}
		}
		if rev == nil {
			return fmt.Errorf("no ControllerRevision matching %s=%q found for %s %s/%s", podLabelKey, podHash, obj.GetKind(), obj.GetNamespace(), obj.GetName())
		}

		key := revisionCacheKey{uid: rev.UID, rv: rev.ResourceVersion}
		mu.Lock()
		if cachedErr, ok := cache[key]; ok {
			mu.Unlock()
			return cachedErr
		}
		mu.Unlock()

		revTemplate, err := podTemplateFromControllerRevision(rev)
		var matchErr error
		if err != nil {
			matchErr = fmt.Errorf("failed to decode template from ControllerRevision %s/%s: %w", rev.Namespace, rev.Name, err)
		} else if !equality.Semantic.DeepEqual(revTemplate, template) {
			matchErr = &lazyTemplateDiffError{want: template, got: revTemplate}
		}

		mu.Lock()
		cache[key] = matchErr
		mu.Unlock()
		return matchErr
	}, nil
}

// GetSpecFromRuntimeObject returns spec of given runtime object.
func GetSpecFromRuntimeObject(obj runtime.Object) (interface{}, error) {
	if obj == nil {
		return nil, nil
	}
	switch typed := obj.(type) {
	case *unstructured.Unstructured:
		return getSpecFromUnstrutured(typed)
	case *corev1.ReplicationController:
		return typed.Spec, nil
	case *appsv1.ReplicaSet:
		return typed.Spec, nil
	case *appsv1.Deployment:
		return typed.Spec, nil
	case *appsv1.StatefulSet:
		return typed.Spec, nil
	case *appsv1.DaemonSet:
		return typed.Spec, nil
	case *batch.Job:
		return typed.Spec, nil
	default:
		return nil, fmt.Errorf("unsupported kind when getting spec: %v", obj)
	}
}

// Note: This function assumes each controller has field Spec.
func getSpecFromUnstrutured(obj *unstructured.Unstructured) (map[string]interface{}, error) {
	spec, ok, err := unstructured.NestedMap(obj.UnstructuredContent(), "spec")
	if err != nil {
		return nil, fmt.Errorf("try to acquire spec failed, %v", err)
	}
	if !ok {
		return nil, fmt.Errorf("try to acquire spec failed, no field spec for obj %s", obj.GetName())
	}
	return spec, nil
}

// GetReplicasFromRuntimeObject returns replicas number from given runtime object.
func GetReplicasFromRuntimeObject(c clientset.Interface, obj runtime.Object) (ReplicasWatcher, error) {
	if obj == nil {
		return &ConstReplicas{0}, nil
	}
	switch typed := obj.(type) {
	case *unstructured.Unstructured:
		return getReplicasFromUnstrutured(c, typed)
	case *corev1.ReplicationController:
		if typed.Spec.Replicas != nil {
			return &ConstReplicas{int(*typed.Spec.Replicas)}, nil
		}
		return &ConstReplicas{0}, nil
	case *appsv1.ReplicaSet:
		if typed.Spec.Replicas != nil {
			return &ConstReplicas{int(*typed.Spec.Replicas)}, nil
		}
		return &ConstReplicas{0}, nil
	case *appsv1.Deployment:
		if typed.Spec.Replicas != nil {
			return &ConstReplicas{int(*typed.Spec.Replicas)}, nil
		}
		return &ConstReplicas{0}, nil
	case *appsv1.StatefulSet:
		if typed.Spec.Replicas != nil {
			return &ConstReplicas{int(*typed.Spec.Replicas)}, nil
		}
		return &ConstReplicas{0}, nil
	case *appsv1.DaemonSet:
		return getDaemonSetNumSchedulableNodes(c, &typed.Spec.Template.Spec)
	case *batch.Job:
		if typed.Spec.Parallelism != nil {
			return &ConstReplicas{int(*typed.Spec.Parallelism)}, nil
		}
		return &ConstReplicas{0}, nil
	default:
		return nil, fmt.Errorf("unsupported kind when getting number of replicas: %v", obj)
	}
}

// getDaemonSetNumSchedulableNodes returns the number of schedulable nodes matching both nodeSelector and NodeAffinity.
func getDaemonSetNumSchedulableNodes(c clientset.Interface, podSpec *corev1.PodSpec) (ReplicasWatcher, error) {
	podSpecCopy := podSpec.DeepCopy()
	addOrUpdateDaemonPodTolerations(podSpecCopy)

	selector, err := labels.ValidatedSelectorFromSet(podSpecCopy.NodeSelector)
	if err != nil {
		return nil, err
	}

	return NewNodeCounter(c, selector, podSpecCopy.Affinity, podSpecCopy.Tolerations), nil
}

// Note: This function assumes each controller has field Spec.Replicas, except DaemonSets and Job.
func getReplicasFromUnstrutured(c clientset.Interface, obj *unstructured.Unstructured) (ReplicasWatcher, error) {
	spec, err := getSpecFromUnstrutured(obj)
	if err != nil {
		return nil, err
	}
	return tryAcquireReplicasFromUnstructuredSpec(c, spec, obj.GetKind())
}

func tryAcquireReplicasFromUnstructuredSpec(c clientset.Interface, spec map[string]interface{}, kind string) (ReplicasWatcher, error) {
	switch kind {
	case "DaemonSet":
		parser, err := newDaemonSetPodSpecParser(spec)
		if err != nil {
			return nil, err
		}
		var podSpec corev1.PodSpec
		if err := parser.getDaemonSetNodeSelectorFromUnstructuredSpec(&podSpec); err != nil {
			return nil, err
		}
		if err := parser.getDaemonSetAffinityFromUnstructuredSpec(&podSpec); err != nil {
			return nil, err
		}
		if err := parser.getDaemonSetTolerationsFromUnstructuredSpec(&podSpec); err != nil {
			return nil, err
		}
		return getDaemonSetNumSchedulableNodes(c, &podSpec)
	case "Job":
		replicas, found, err := unstructured.NestedInt64(spec, "parallelism")
		if err != nil {
			return nil, fmt.Errorf("try to acquire job parallelism failed, %v", err)
		}
		if !found {
			return &ConstReplicas{0}, nil
		}
		return &ConstReplicas{int(replicas)}, nil
	default:
		replicas, found, err := unstructured.NestedInt64(spec, "replicas")
		if err != nil {
			return nil, fmt.Errorf("try to acquire replicas failed, %v", err)
		}
		if !found {
			return &ConstReplicas{0}, nil
		}
		return &ConstReplicas{int(replicas)}, nil
	}
}

type daemonSetPodSpecParser map[string]interface{}

func newDaemonSetPodSpecParser(spec map[string]interface{}) (daemonSetPodSpecParser, error) {
	template, found, err := unstructured.NestedMap(spec, "template")
	if err != nil || !found {
		return nil, err
	}
	podSpec, found, err := unstructured.NestedMap(template, "spec")
	if err != nil || !found {
		return nil, err
	}
	return podSpec, nil
}

func (p daemonSetPodSpecParser) getDaemonSetNodeSelectorFromUnstructuredSpec(spec *corev1.PodSpec) error {
	nodeSelector, _, err := unstructured.NestedStringMap(p, "nodeSelector")
	spec.NodeSelector = nodeSelector
	return err
}

func (p daemonSetPodSpecParser) getDaemonSetAffinityFromUnstructuredSpec(spec *corev1.PodSpec) error {
	unstructuredAffinity, found, err := unstructured.NestedMap(p, "affinity")
	if err != nil || !found {
		return err
	}
	affinity := &corev1.Affinity{}
	err = runtime.DefaultUnstructuredConverter.FromUnstructured(unstructuredAffinity, affinity)
	spec.Affinity = affinity
	return err
}

func addOrUpdateTolerationInPodSpec(spec *corev1.PodSpec, toleration *corev1.Toleration) {
	var newTolerations []corev1.Toleration
	updated := false
	for i := range spec.Tolerations {
		if toleration.MatchToleration(&spec.Tolerations[i]) {
			newTolerations = append(newTolerations, *toleration)
			updated = true
			continue
		}
		newTolerations = append(newTolerations, spec.Tolerations[i])
	}
	if !updated {
		newTolerations = append(newTolerations, *toleration)
	}
	spec.Tolerations = newTolerations
}

// addOrUpdateDaemonPodTolerations adds tolerations that are added to each pod
// by daemonset controller.
// NOTICE: keep in sync with
//
//	https://github.com/kubernetes/kubernetes/blob/release-1.32/pkg/controller/daemon/util/daemonset_util.go#L48
func addOrUpdateDaemonPodTolerations(spec *corev1.PodSpec) {
	tolerations := []corev1.Toleration{
		{
			Key:      corev1.TaintNodeNotReady,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoExecute,
		},
		{
			Key:      corev1.TaintNodeUnreachable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoExecute,
		},
		{
			Key:      corev1.TaintNodeDiskPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodeMemoryPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodePIDPressure,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
		{
			Key:      corev1.TaintNodeUnschedulable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		},
	}

	if spec.HostNetwork {
		tolerations = append(tolerations, corev1.Toleration{
			Key:      corev1.TaintNodeNetworkUnavailable,
			Operator: corev1.TolerationOpExists,
			Effect:   corev1.TaintEffectNoSchedule,
		})
	}
	for i := range tolerations {
		addOrUpdateTolerationInPodSpec(spec, &tolerations[i])
	}
}

func (p daemonSetPodSpecParser) getDaemonSetTolerationsFromUnstructuredSpec(spec *corev1.PodSpec) error {
	unstructuredTolerations, found, err := unstructured.NestedSlice(p, "tolerations")
	if err != nil || !found {
		return err
	}
	for _, unstructuredToleration := range unstructuredTolerations {
		var toleration corev1.Toleration
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(unstructuredToleration.(map[string]interface{}), &toleration)
		if err != nil {
			break
		}
		addOrUpdateTolerationInPodSpec(spec, &toleration)
	}
	return err
}

// IsEqualRuntimeObjectsSpec returns true if given runtime objects have identical specs.
func IsEqualRuntimeObjectsSpec(runtimeObj1, runtimeObj2 runtime.Object) (bool, error) {
	runtimeObj1Spec, err := GetSpecFromRuntimeObject(runtimeObj1)
	if err != nil {
		return false, err
	}
	runtimeObj2Spec, err := GetSpecFromRuntimeObject(runtimeObj2)
	if err != nil {
		return false, err
	}

	return equality.Semantic.DeepEqual(runtimeObj1Spec, runtimeObj2Spec), nil
}

// GetNumObjectsMatchingSelector returns number of objects matching the given selector.
func GetNumObjectsMatchingSelector(c dynamic.Interface, namespace string, resource schema.GroupVersionResource, labelSelector labels.Selector) (int, error) {
	var numObjects int
	listFunc := func() error {
		list, err := c.Resource(resource).Namespace(namespace).List(context.TODO(), metav1.ListOptions{LabelSelector: labelSelector.String()})
		if err != nil {
			return err
		}
		numObjects = len(list.Items)
		return nil
	}
	err := client.RetryWithExponentialBackOff(client.RetryFunction(listFunc))
	return numObjects, err
}

// The pod can only schedule onto nodes that satisfy requirements in NodeAffinity.
func podMatchesNodeAffinity(affinity *corev1.Affinity, node *corev1.Node) (bool, error) {
	// 1. nil NodeSelector matches all nodes (i.e. does not filter out any nodes)
	// 2. nil []NodeSelectorTerm (equivalent to non-nil empty NodeSelector) matches no nodes
	// 3. zero-length non-nil []NodeSelectorTerm matches no nodes also, just for simplicity
	// 4. nil []NodeSelectorRequirement (equivalent to non-nil empty NodeSelectorTerm) matches no nodes
	// 5. zero-length non-nil []NodeSelectorRequirement matches no nodes also, just for simplicity
	// 6. non-nil empty NodeSelectorRequirement is not allowed
	if affinity != nil && affinity.NodeAffinity != nil {
		nodeAffinity := affinity.NodeAffinity
		// if no required NodeAffinity requirements, will do no-op, means select all nodes.
		if nodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
			return true, nil
		}
		return corev1helpers.MatchNodeSelectorTerms(node, nodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution)
	}
	return true, nil
}
