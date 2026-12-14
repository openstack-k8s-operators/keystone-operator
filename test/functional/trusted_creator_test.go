/*
Copyright 2026.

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

package functional_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	webhookv1beta1 "github.com/openstack-k8s-operators/keystone-operator/internal/webhook/v1beta1"
)

// requestContext builds a context that carries an admission request issued by
// the given user, the way the webhook server hands it to a validator.
func requestContext(username string, groups []string) context.Context {
	return admission.NewContextWithRequest(context.Background(), admission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{
				Username: username,
				Groups:   groups,
			},
		},
	})
}

// setTrustedNamespaces sets TRUSTED_OPERATOR_NAMESPACES for the duration of the
// test. An empty value unsets the variable so the built-in default applies.
func setTrustedNamespaces(t *testing.T, value string) {
	t.Helper()
	if value == "" {
		t.Setenv(webhookv1beta1.TrustedOperatorNamespacesEnv, "")
		return
	}
	t.Setenv(webhookv1beta1.TrustedOperatorNamespacesEnv, value)
}

// setOperatorNamespace simulates the operator running in the given namespace by
// pointing the projected ServiceAccount namespace file at a fixture. An empty
// namespace leaves the file missing, which is what running outside a cluster
// (envtest, this suite) looks like.
func setOperatorNamespace(t *testing.T, namespace string) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "namespace")
	if namespace != "" {
		if err := os.WriteFile(path, []byte(namespace+"\n"), 0o600); err != nil {
			t.Fatalf("cannot write the operator namespace fixture: %v", err)
		}
	}

	t.Cleanup(webhookv1beta1.SetOperatorNamespaceFileForTest(path))
}

// TestTrustedOperatorNamespaces covers the parsing of the
// TRUSTED_OPERATOR_NAMESPACES knob, including the built-in default.
func TestTrustedOperatorNamespaces(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{
			name:  "unset falls back to the OLM install namespace",
			value: "",
			want:  []string{"openstack-operators"},
		},
		{
			name:  "single namespace",
			value: "openstack-operators",
			want:  []string{"openstack-operators"},
		},
		{
			name:  "comma separated namespaces with padding and duplicates",
			value: " openstack-operators , my-operators ,openstack-operators, ",
			want:  []string{"openstack-operators", "my-operators"},
		},
		{
			name:  "only separators falls back to the OLM install namespace",
			value: " , , ",
			want:  []string{"openstack-operators"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTrustedNamespaces(t, tt.value)
			got := webhookv1beta1.TrustedOperatorNamespaces()
			if !slices.Equal(got, tt.want) {
				t.Fatalf("TrustedOperatorNamespaces() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestOperatorNamespace covers the resolution of the namespace the operator
// itself runs in, which is what makes the operator trust its own ServiceAccount
// even when it is installed outside the default trusted namespace (a stock
// `make deploy` installs it into keystone-operator-system).
func TestOperatorNamespace(t *testing.T) {
	t.Run("reads and trims the projected ServiceAccount namespace", func(t *testing.T) {
		setOperatorNamespace(t, "keystone-operator-system")

		if got := webhookv1beta1.OperatorNamespace(); got != "keystone-operator-system" {
			t.Fatalf("OperatorNamespace() = %q, want %q",
				got, "keystone-operator-system")
		}
	})

	t.Run("is empty when the projected file is missing", func(t *testing.T) {
		setOperatorNamespace(t, "")

		if got := webhookv1beta1.OperatorNamespace(); got != "" {
			t.Fatalf("OperatorNamespace() = %q, want an empty string", got)
		}
	})

	t.Run("is empty when the projected file is empty", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "namespace")
		if err := os.WriteFile(path, []byte(" \n"), 0o600); err != nil {
			t.Fatalf("cannot write the operator namespace fixture: %v", err)
		}
		t.Cleanup(webhookv1beta1.SetOperatorNamespaceFileForTest(path))

		if got := webhookv1beta1.OperatorNamespace(); got != "" {
			t.Fatalf("OperatorNamespace() = %q, want an empty string", got)
		}
	})
}

// TestAuthorizeTrustedCreator is the table driven test of the admission gate
// that protects the operator-internal Keystone CRs.
func TestAuthorizeTrustedCreator(t *testing.T) {
	tests := []struct {
		name              string
		trustedNamespace  string
		operatorNamespace string
		username          string
		groups            []string
		wantErr           bool
	}{
		{
			name:     "cluster admin user kube:admin is allowed",
			username: "kube:admin",
			groups:   []string{"system:authenticated"},
		},
		{
			name:     "cluster admin user system:admin is allowed",
			username: "system:admin",
			groups:   []string{"system:authenticated"},
		},
		{
			// The OpenShift OAuth cluster admin holds cluster-admin through a
			// direct ClusterRoleBinding on the user, so it belongs to no cluster
			// admin group at all.
			name:     "OpenShift OAuth cluster admin kubeadmin is allowed",
			username: "kubeadmin",
			groups:   []string{"system:authenticated:oauth", "system:authenticated"},
		},
		{
			name:     "member of system:cluster-admins is allowed",
			username: "anyone",
			groups:   []string{"system:authenticated", "system:cluster-admins"},
		},
		{
			name:     "member of cluster-admins is allowed",
			username: "anyone",
			groups:   []string{"cluster-admins"},
		},
		{
			name:     "member of system:masters is allowed",
			username: "anyone",
			groups:   []string{"system:authenticated", "system:masters"},
		},
		{
			name:     "service account in the default operator namespace is allowed",
			username: "system:serviceaccount:openstack-operators:keystone-operator",
			groups:   []string{"system:serviceaccounts"},
		},
		{
			name:             "service account in an env configured namespace is allowed",
			trustedNamespace: "my-operators",
			username:         "system:serviceaccount:my-operators:keystone-operator",
			groups:           []string{"system:serviceaccounts"},
		},
		{
			name:             "service account in the second of two configured namespaces is allowed",
			trustedNamespace: "other-operators,my-operators",
			username:         "system:serviceaccount:my-operators:keystone-operator",
		},
		{
			// A stock `make deploy` installs the controller into the kustomize
			// default namespace, which is not in the env knob and must still be
			// able to author its own KeystoneService/KeystoneEndpoint children.
			name:              "service account in the operator's own namespace is allowed",
			operatorNamespace: "keystone-operator-system",
			username:          "system:serviceaccount:keystone-operator-system:keystone-operator",
		},
		{
			name:              "service account in the operator's own namespace is allowed with a different env list",
			trustedNamespace:  "other-operators",
			operatorNamespace: "keystone-operator-system",
			username:          "system:serviceaccount:keystone-operator-system:keystone-operator",
		},
		{
			name:              "service account in the operator's own namespace is allowed with an empty env",
			operatorNamespace: "keystone-operator-system",
			username:          "system:serviceaccount:keystone-operator-system:keystone-operator",
			groups:            []string{"system:serviceaccounts"},
		},
		{
			name:              "service account in a namespace that only shares a prefix with the operator's own one is denied",
			operatorNamespace: "keystone-operator-system",
			username:          "system:serviceaccount:keystone-operator-system-evil:builder",
			wantErr:           true,
		},
		{
			name:              "service account in the operator's own namespace is denied when the own namespace is unknown",
			operatorNamespace: "",
			username:          "system:serviceaccount:keystone-operator-system:keystone-operator",
			wantErr:           true,
		},
		{
			name:     "tenant user is denied",
			username: "tenant-user",
			groups:   []string{"system:authenticated"},
			wantErr:  true,
		},
		{
			name:             "service account in an unlisted namespace is denied",
			trustedNamespace: "my-operators",
			username:         "system:serviceaccount:tenant-namespace:builder",
			wantErr:          true,
		},
		{
			name:     "service account in a namespace that only shares a prefix is denied",
			username: "system:serviceaccount:openstack-operators-evil:builder",
			wantErr:  true,
		},
		{
			name:     "service account name that embeds a trusted namespace later is denied",
			username: "system:serviceaccount:tenant-namespace:openstack-operators",
			wantErr:  true,
		},
		{
			name:    "anonymous request is denied",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setTrustedNamespaces(t, tt.trustedNamespace)
			setOperatorNamespace(t, tt.operatorNamespace)

			err := webhookv1beta1.AuthorizeTrustedCreator(
				requestContext(tt.username, tt.groups), "KeystoneService")

			if tt.wantErr && err == nil {
				t.Fatalf("AuthorizeTrustedCreator() allowed user %q, want a rejection",
					tt.username)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("AuthorizeTrustedCreator() rejected user %q: %v",
					tt.username, err)
			}
		})
	}
}

// TestAuthorizeTrustedCreatorRejectionMessage makes sure the rejection is
// actionable: it has to name the user and the environment knob.
func TestAuthorizeTrustedCreatorRejectionMessage(t *testing.T) {
	setTrustedNamespaces(t, "")

	err := webhookv1beta1.AuthorizeTrustedCreator(
		requestContext("tenant-user", []string{"system:authenticated"}), "KeystoneService")
	if err == nil {
		t.Fatal("AuthorizeTrustedCreator() allowed a tenant user")
	}

	for _, want := range []string{
		"tenant-user",
		webhookv1beta1.TrustedOperatorNamespacesEnv,
		webhookv1beta1.DefaultTrustedOperatorNamespace,
		"KeystoneService",
		// The enumeration of the admitted cluster admin identities has to stay
		// accurate, it is the only hint a rejected admin gets.
		"kube:admin",
		"system:admin",
		"kubeadmin",
		"system:cluster-admins",
		"cluster-admins",
		"system:masters",
		// The own namespace is always trusted and the knob only ADDS to it.
		"operator's own namespace",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("rejection message %q does not mention %q", err.Error(), want)
		}
	}
}

// TestAuthorizeTrustedCreatorWithoutAdmissionRequest makes sure the gate fails
// closed when the admission request is missing from the context.
func TestAuthorizeTrustedCreatorWithoutAdmissionRequest(t *testing.T) {
	setTrustedNamespaces(t, "")

	if err := webhookv1beta1.AuthorizeTrustedCreator(
		context.Background(), "KeystoneEndpoint"); err == nil {
		t.Fatal("AuthorizeTrustedCreator() allowed a request without an admission request")
	}
}

// crValidator is the subset of webhook.CustomValidator exercised by the tests.
type crValidator interface {
	ValidateCreate(ctx context.Context, obj runtime.Object) (admission.Warnings, error)
	ValidateUpdate(ctx context.Context, oldObj, newObj runtime.Object) (admission.Warnings, error)
	ValidateDelete(ctx context.Context, obj runtime.Object) (admission.Warnings, error)
}

// TestCustomValidatorTrustGate drives every webhook with synthetic admission
// requests, the way the API server would call them.
func TestCustomValidatorTrustGate(t *testing.T) {
	serviceObj := &keystonev1.KeystoneService{}
	serviceObj.Name = "my-service"
	serviceObj.Namespace = "tenant-namespace"

	endpointObj := &keystonev1.KeystoneEndpoint{}
	endpointObj.Name = "my-endpoint"
	endpointObj.Namespace = "tenant-namespace"

	applicationCredentialObj := &keystonev1.KeystoneApplicationCredential{}
	applicationCredentialObj.Name = "my-application-credential"
	applicationCredentialObj.Namespace = "tenant-namespace"

	tests := []struct {
		name      string
		validator crValidator
		obj       runtime.Object
	}{
		{
			name:      "KeystoneService",
			validator: &webhookv1beta1.KeystoneServiceCustomValidator{},
			obj:       serviceObj,
		},
		{
			name:      "KeystoneEndpoint",
			validator: &webhookv1beta1.KeystoneEndpointCustomValidator{},
			obj:       endpointObj,
		},
		{
			name:      "KeystoneApplicationCredential",
			validator: &webhookv1beta1.KeystoneApplicationCredentialCustomValidator{},
			obj:       applicationCredentialObj,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name+" rejected a tenant user on create", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			_, err := tt.validator.ValidateCreate(
				requestContext("tenant-user", []string{"system:authenticated"}), tt.obj)
			if err == nil {
				t.Fatal("ValidateCreate() accepted a tenant user")
			}
			if !strings.Contains(err.Error(), "tenant-user") {
				t.Errorf("rejection %q does not name the user", err.Error())
			}
		})

		t.Run(tt.name+" rejected a tenant user on update", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			_, err := tt.validator.ValidateUpdate(
				requestContext("tenant-user", []string{"system:authenticated"}), tt.obj, tt.obj)
			if err == nil {
				t.Fatal("ValidateUpdate() accepted a tenant user")
			}
		})

		t.Run(tt.name+" accepted a cluster admin on create", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateCreate(
				requestContext("kube:admin", nil), tt.obj); err != nil {
				t.Fatalf("ValidateCreate() rejected kube:admin: %v", err)
			}
		})

		t.Run(tt.name+" accepted the OpenShift OAuth cluster admin on create", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateCreate(
				requestContext("kubeadmin",
					[]string{"system:authenticated:oauth", "system:authenticated"}),
				tt.obj); err != nil {
				t.Fatalf("ValidateCreate() rejected kubeadmin: %v", err)
			}
		})

		t.Run(tt.name+" accepted a cluster admin group member on update", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateUpdate(
				requestContext("anyone", []string{"system:cluster-admins"}), tt.obj, tt.obj); err != nil {
				t.Fatalf("ValidateUpdate() rejected a cluster admin group member: %v", err)
			}
		})

		t.Run(tt.name+" accepted a service account in the default operator namespace", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateCreate(
				requestContext("system:serviceaccount:openstack-operators:keystone-operator", nil),
				tt.obj); err != nil {
				t.Fatalf("ValidateCreate() rejected an operator service account: %v", err)
			}
		})

		t.Run(tt.name+" accepted a service account in an env configured namespace", func(t *testing.T) {
			setTrustedNamespaces(t, "my-operators")
			if _, err := tt.validator.ValidateCreate(
				requestContext("system:serviceaccount:my-operators:keystone-operator", nil),
				tt.obj); err != nil {
				t.Fatalf("ValidateCreate() rejected an operator service account: %v", err)
			}
		})

		t.Run(tt.name+" rejected a service account in an unlisted namespace", func(t *testing.T) {
			setTrustedNamespaces(t, "my-operators")
			_, err := tt.validator.ValidateCreate(
				requestContext("system:serviceaccount:tenant-namespace:default", nil), tt.obj)
			if err == nil {
				t.Fatal("ValidateCreate() accepted a service account from an unlisted namespace")
			}
		})

		t.Run(tt.name+" does not gate delete", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateDelete(
				requestContext("tenant-user", nil), tt.obj); err != nil {
				t.Fatalf("ValidateDelete() rejected a tenant user: %v", err)
			}
		})

		t.Run(tt.name+" rejected an unexpected object type", func(t *testing.T) {
			setTrustedNamespaces(t, "")
			if _, err := tt.validator.ValidateCreate(
				requestContext("kube:admin", nil), &keystonev1.KeystoneAPI{}); err == nil {
				t.Fatal("ValidateCreate() accepted an unexpected object type")
			}
		})
	}
}
