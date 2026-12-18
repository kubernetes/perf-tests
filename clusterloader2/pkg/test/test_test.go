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

package test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/perf-tests/clusterloader2/api"
	"k8s.io/perf-tests/clusterloader2/pkg/config"
	"k8s.io/perf-tests/clusterloader2/pkg/errors"
)

type compileTestContext struct {
	mockContext
	clusterLoaderConfig *config.ClusterLoaderConfig
	testScenario        *api.TestScenario
}

func (c *compileTestContext) GetClusterLoaderConfig() *config.ClusterLoaderConfig {
	return c.clusterLoaderConfig
}

func (c *compileTestContext) GetTestScenario() *api.TestScenario {
	return c.testScenario
}

func compileTestFiles(t *testing.T, files map[string]string) (*api.Config, *errors.ErrorList) {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		fullPath := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("creating dir for %q: %v", rel, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("writing %q: %v", rel, err)
		}
	}
	ctx := &compileTestContext{
		mockContext: mockContext{
			templateProvider: config.NewTemplateProvider(basepathFS(dir)),
		},
		clusterLoaderConfig: &config.ClusterLoaderConfig{},
		testScenario: &api.TestScenario{
			ConfigPath: filepath.Join(dir, "config.yaml"),
		},
	}
	return CompileTestConfig(ctx)
}

func configYAMLWithSteps(stepsYAML string) string {
	return `
name: test
namespace:
  number: 1
  deleteStaleNamespaces: false
  deleteAutomanagedNamespaces: false
tuningSets:
- name: Uniform5qps
  qpsLoad:
    qps: 5
steps:
` + strings.TrimPrefix(stepsYAML, "\n")
}

func singlePhaseStepYAML(stepName string, replicas int, templatePaths ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `- name: %s
  phases:
  - namespaceRange:
      min: 1
      max: 1
    replicasPerNamespace: %d
    tuningSet: Uniform5qps
    objectBundle:
`, stepName, replicas)
	for i, path := range templatePaths {
		fmt.Fprintf(&b, "    - basename: obj-%d\n      objectTemplatePath: %s\n", i, path)
	}
	return b.String()
}

func configYAMLWithTemplates(templatePaths ...string) string {
	return configYAMLWithSteps(singlePhaseStepYAML("Create objects", 1, templatePaths...))
}

func TestCompileTestConfigObjectTemplateValidation(t *testing.T) {
	tests := []struct {
		name              string
		files             map[string]string
		wantErrIs         error
		wantErrSubstrings []string
	}{
		{
			name: "valid object templates pass compilation",
			files: map[string]string{
				"config.yaml": configYAMLWithTemplates("pod.yaml", "deployment.yaml", "conditional-np.yaml"),
				"pod.yaml": `
apiVersion: v1
kind: Pod
metadata:
  name: {{.Name}}
`,
				"deployment.yaml": `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{.Name}}
`,
				"conditional-np.yaml": `
{{if eq (Mod .Index 10) 0}}
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: {{.Name}}
{{end}}
`,
			},
		},
		{
			name: "fails fast on parameterized apiVersion and kind",
			files: map[string]string{
				"config.yaml": configYAMLWithTemplates("bad-apiversion.yaml", "bad-kind.yaml"),
				"bad-apiversion.yaml": `
apiVersion: kueue.x-k8s.io/{{$Version}}
kind: Workload
metadata:
  name: {{.Name}}
`,
				"bad-kind.yaml": `
apiVersion: v1
kind: {{$Kind}}
metadata:
  name: {{.Name}}
`,
			},
			wantErrSubstrings: []string{
				"bad-apiversion.yaml",
				`apiVersion="kueue.x-k8s.io/"`,
				"bad-kind.yaml",
				`apiVersion="v1" kind=""`,
				"apiVersion and kind must not be parameterized",
			},
		},
		{
			name: "validates object templates inside flattened modules",
			files: map[string]string{
				"config.yaml": configYAMLWithSteps(`
- module:
    path: modules/step.yaml
`),
				"modules/step.yaml": "steps:\n" + singlePhaseStepYAML("Module step", 1, "modules/bad.yaml"),
				"modules/bad.yaml": `
apiVersion: {{$Group}}/v1
kind: Workload
metadata:
  name: {{.Name}}
`,
			},
			wantErrSubstrings: []string{
				"modules/bad.yaml",
				`apiVersion="/v1"`,
			},
		},
		{
			name: "rejects empty and objectless template files",
			files: map[string]string{
				"config.yaml":        configYAMLWithTemplates("empty.yaml", "comments-only.yaml"),
				"empty.yaml":         "   \n",
				"comments-only.yaml": "# just a comment\n---\n",
			},
			wantErrIs: config.ErrorEmptyFile,
			wantErrSubstrings: []string{
				"empty.yaml",
				"comments-only.yaml",
				"contains no objects",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testConfig, errList := compileTestFiles(t, tc.files)
			wantErr := tc.wantErrIs != nil || len(tc.wantErrSubstrings) > 0
			if !wantErr {
				if errList == nil || !errList.IsEmpty() {
					t.Fatalf("CompileTestConfig() unexpected errors: %v", errList)
				}
				if testConfig == nil {
					t.Fatal("CompileTestConfig() returned nil config")
				}
				return
			}
			if testConfig == nil {
				t.Fatalf("CompileTestConfig() returned nil config (errors: %v); expected compiled config for debugging", errList)
			}
			if errList == nil || errList.IsEmpty() {
				t.Fatal("CompileTestConfig() succeeded, want validation errors")
			}
			if tc.wantErrIs != nil && !errList.Has(tc.wantErrIs) {
				t.Errorf("CompileTestConfig() errors = %q, want error wrapping %v", errList.String(), tc.wantErrIs)
			}
			errStr := errList.String()
			for _, want := range tc.wantErrSubstrings {
				if !strings.Contains(errStr, want) {
					t.Errorf("CompileTestConfig() errors = %q, want substring %q", errStr, want)
				}
			}
		})
	}

	t.Run("deduplicates repeated objectTemplatePath errors across steps and phases", func(t *testing.T) {
		testConfig, errList := compileTestFiles(t, map[string]string{
			"config.yaml": configYAMLWithSteps(
				singlePhaseStepYAML("Create objects", 1, "repeated-bad.yaml", "repeated-bad.yaml") +
					singlePhaseStepYAML("Delete objects", 0, "repeated-bad.yaml"),
			),
			"repeated-bad.yaml": `
apiVersion: {{$ApiVersion}}
kind: Pod
metadata:
  name: {{.Name}}
`,
		})
		if testConfig == nil {
			t.Fatalf("CompileTestConfig() returned nil config (errors: %v); expected compiled config for debugging", errList)
		}
		if errList == nil || errList.IsEmpty() {
			t.Fatal("CompileTestConfig() succeeded, want validation error")
		}
		errStr := errList.String()
		if got := strings.Count(errStr, "repeated-bad.yaml"); got != 1 {
			t.Errorf("expected error for repeated-bad.yaml once, got %d occurrences in: %s", got, errStr)
		}
		if strings.Contains(errStr, "\n") {
			t.Errorf("expected single deduplicated error, got multiple errors: %s", errStr)
		}
	})
}
