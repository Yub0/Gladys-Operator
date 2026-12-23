package v1alpha1

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"
)

type crdSchema struct {
	structural *schema.Structural
	validator  validation.SchemaValidator
}

func loadCRDSchema(t *testing.T) crdSchema {
	t.Helper()
	path := filepath.Join("..", "..", "config", "crd", "bases", "gladysassistant.com_gladysintegrations.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read CRD manifest: %v", err)
	}
	var crd apiextensionsv1.CustomResourceDefinition
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatalf("decode CRD manifest: %v", err)
	}
	if len(crd.Spec.Versions) != 1 || crd.Spec.Versions[0].Schema == nil || crd.Spec.Versions[0].Schema.OpenAPIV3Schema == nil {
		t.Fatalf("CRD manifest does not expose a single schema")
	}
	v1Schema := crd.Spec.Versions[0].Schema.OpenAPIV3Schema
	internal := &apiextensions.JSONSchemaProps{}
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v1Schema, internal, nil); err != nil {
		t.Fatalf("convert CRD schema: %v", err)
	}
	structural, err := schema.NewStructural(internal)
	if err != nil {
		t.Fatalf("build structural schema: %v", err)
	}
	validator, _, err := validation.NewSchemaValidator(internal)
	if err != nil {
		t.Fatalf("build schema validator: %v", err)
	}
	return crdSchema{structural: structural, validator: validator}
}

func applyCRD(t *testing.T, cs crdSchema, manifest string) (map[string]interface{}, field.ErrorList) {
	t.Helper()
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal([]byte(manifest), u); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	defaulting.Default(u.Object, cs.structural)
	errs := validation.ValidateCustomResource(field.NewPath(""), u.Object, cs.validator)
	return u.Object, errs
}

const minimalManifest = `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
`

func TestDefaultsAppliedOnMinimalCR(t *testing.T) {
	cs := loadCRDSchema(t)
	obj, errs := applyCRD(t, cs, minimalManifest)
	if len(errs) != 0 {
		t.Fatalf("minimal CR rejected: %v", errs)
	}
	spec, found, err := unstructured.NestedMap(obj, "spec")
	if err != nil || !found {
		t.Fatalf("spec missing after defaulting: %v", err)
	}
	if got, _, _ := unstructured.NestedString(spec, "imagePullPolicy"); got != "IfNotPresent" {
		t.Errorf("imagePullPolicy default = %q, want IfNotPresent", got)
	}
	if got, _, _ := unstructured.NestedString(spec, "desiredState"); got != "Stopped" {
		t.Errorf("desiredState default = %q, want Stopped", got)
	}
	if got, _, _ := unstructured.NestedString(spec, "resources", "memory"); got != "256Mi" {
		t.Errorf("resources.memory default = %q, want 256Mi", got)
	}
	if got, _, _ := unstructured.NestedString(spec, "resources", "cpu"); got != "500m" {
		t.Errorf("resources.cpu default = %q, want 500m", got)
	}
	if got, found, _ := unstructured.NestedBool(spec, "security", "readOnlyRootFilesystem"); !found || !got {
		t.Errorf("security.readOnlyRootFilesystem default = %v (found=%v), want true", got, found)
	}
}

func TestPartialNestedDefaults(t *testing.T) {
	cs := loadCRDSchema(t)
	manifest := `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  resources:
    memory: 128Mi
  security:
    readOnlyRootFilesystem: false
  storage:
    subPath: external-integrations/demo
`
	obj, errs := applyCRD(t, cs, manifest)
	if len(errs) != 0 {
		t.Fatalf("CR rejected: %v", errs)
	}
	spec, _, _ := unstructured.NestedMap(obj, "spec")
	if got, _, _ := unstructured.NestedString(spec, "resources", "memory"); got != "128Mi" {
		t.Errorf("resources.memory = %q, want 128Mi", got)
	}
	if got, _, _ := unstructured.NestedString(spec, "resources", "cpu"); got != "500m" {
		t.Errorf("resources.cpu default = %q, want 500m", got)
	}
	if got, found, _ := unstructured.NestedBool(spec, "security", "readOnlyRootFilesystem"); !found || got {
		t.Errorf("security.readOnlyRootFilesystem = %v (found=%v), want false", got, found)
	}
}

func TestValidationRejectsInvalidCRs(t *testing.T) {
	cs := loadCRDSchema(t)
	cases := []struct {
		name     string
		manifest string
		field    string
	}{
		{
			name: "missing selector",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.selector",
		},
		{
			name: "missing image",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.image",
		},
		{
			name: "missing hostApiUrl",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.hostApiUrl",
		},
		{
			name: "missing auth",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.auth",
		},
		{
			name: "auth missing key",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.auth.key",
		},
		{
			name: "missing storage",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
`,
			field: "spec.storage",
		},
		{
			name: "storage missing subPath",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage: {}
`,
			field: "spec.storage.subPath",
		},
		{
			name: "negative runToken",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
  runToken: -1
`,
			field: "spec.runToken",
		},
		{
			name: "invalid desiredState",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
  desiredState: Paused
`,
			field: "spec.desiredState",
		},
		{
			name: "invalid imagePullPolicy",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  imagePullPolicy: Sometimes
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
`,
			field: "spec.imagePullPolicy",
		},
		{
			name: "invalid status phase",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
spec:
  selector: demo
  image: ghcr.io/example/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  hostApiUrl: http://gladys.gladys.svc.cluster.local:1443
  auth:
    secretName: gladys-demo-token
    key: token
  storage:
    subPath: external-integrations/demo
status:
  phase: Bogus
`,
			field: "status.phase",
		},
		{
			name: "missing spec",
			manifest: `
apiVersion: gladysassistant.com/v1alpha1
kind: GladysIntegration
metadata:
  name: gladys-demo
`,
			field: "spec",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, errs := applyCRD(t, cs, tc.manifest)
			for _, err := range errs {
				if strings.TrimPrefix(strings.TrimPrefix(err.Field, "[]"), ".") == tc.field {
					return
				}
			}
			t.Fatalf("expected validation error on %q, got %v", tc.field, errs)
		})
	}
}

func TestValidStatusPhasesAccepted(t *testing.T) {
	cs := loadCRDSchema(t)
	for _, phase := range []string{"Pending", "Running", "Exited", "Stopped", "Error"} {
		t.Run(phase, func(t *testing.T) {
			manifest := minimalManifest + "status:\n  phase: " + phase + "\n  observedGeneration: 1\n"
			if _, errs := applyCRD(t, cs, manifest); len(errs) != 0 {
				t.Fatalf("phase %q rejected: %v", phase, errs)
			}
		})
	}
}

func TestSampleManifestValid(t *testing.T) {
	cs := loadCRDSchema(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "samples", "gladysassistant_v1alpha1_gladysintegration.yaml"))
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	if _, errs := applyCRD(t, cs, string(raw)); len(errs) != 0 {
		t.Fatalf("sample manifest rejected: %v", errs)
	}
}
