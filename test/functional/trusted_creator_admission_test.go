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
	"os"

	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	webhookv1beta1 "github.com/openstack-k8s-operators/keystone-operator/internal/webhook/v1beta1"
)

// This exercises the KeystoneService/KeystoneEndpoint validating webhooks
// against a real API server, where the admission request carries the identity of
// the impersonated caller. It shows that a tenant who is allowed by RBAC to
// create these CRs in its own namespace is still rejected by the trust gate,
// while an operator ServiceAccount from a trusted namespace is accepted.
var _ = Describe("KeystoneService/KeystoneEndpoint trusted creator admission", func() {
	const (
		tenantUser             = "tenant-user"
		untrustedNamespace     = "untrusted-namespace"
		operatorServiceAccount = "keystone-operator"
	)

	var (
		serviceName  types.NamespacedName
		endpointName types.NamespacedName
	)

	// as returns a client that impersonates the given user.
	as := func(username string) client.Client {
		impersonated := rest.CopyConfig(cfg)
		impersonated.Impersonate = rest.ImpersonationConfig{UserName: username}
		impersonatingClient, err := client.New(impersonated, client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		return impersonatingClient
	}

	newService := func(name types.NamespacedName) *keystonev1.KeystoneService {
		return &keystonev1.KeystoneService{
			ObjectMeta: metav1.ObjectMeta{Name: name.Name, Namespace: name.Namespace},
			Spec: keystonev1.KeystoneServiceSpec{
				ServiceType:      "compute",
				ServiceName:      "nova",
				Enabled:          true,
				ServiceUser:      "nova",
				Secret:           SecretName,
				PasswordSelector: "NovaPassword",
			},
		}
	}

	newEndpoint := func(name types.NamespacedName) *keystonev1.KeystoneEndpoint {
		return &keystonev1.KeystoneEndpoint{
			ObjectMeta: metav1.ObjectMeta{Name: name.Name, Namespace: name.Namespace},
			Spec: keystonev1.KeystoneEndpointSpec{
				ServiceName: "nova",
				Endpoints: map[string]string{
					"public":   "http://nova-public.example.com:8774",
					"internal": "http://nova-internal.example.com:8774",
				},
			},
		}
	}

	BeforeEach(func() {
		serviceName = types.NamespacedName{Name: "trust-gate-service", Namespace: namespace}
		endpointName = types.NamespacedName{Name: "trust-gate-endpoint", Namespace: namespace}

		// The test namespace plays the role of the operator install namespace.
		Expect(os.Setenv(
			webhookv1beta1.TrustedOperatorNamespacesEnv, namespace)).To(Succeed())
		DeferCleanup(func() {
			_ = os.Unsetenv(webhookv1beta1.TrustedOperatorNamespacesEnv)
		})

		// Give the impersonated users the RBAC they would have on a real cluster:
		// a tenant with "edit" in the namespace can create and update these CRs,
		// so the rejection has to come from the admission webhook, not from RBAC.
		role := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "keystone-cr-editor", Namespace: namespace},
			Rules: []rbacv1.PolicyRule{{
				APIGroups: []string{"keystone.openstack.org"},
				Resources: []string{"keystoneservices", "keystoneendpoints"},
				Verbs:     []string{"create", "update", "patch", "get", "list", "delete"},
			}},
		}
		Expect(k8sClient.Create(ctx, role)).To(Succeed())

		binding := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "keystone-cr-editor", Namespace: namespace},
			RoleRef: rbacv1.RoleRef{
				APIGroup: rbacv1.GroupName,
				Kind:     "Role",
				Name:     role.Name,
			},
			Subjects: []rbacv1.Subject{
				{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: tenantUser},
				{
					Kind:     rbacv1.UserKind,
					APIGroup: rbacv1.GroupName,
					Name:     "system:serviceaccount:" + namespace + ":" + operatorServiceAccount,
				},
				{
					Kind:     rbacv1.UserKind,
					APIGroup: rbacv1.GroupName,
					Name:     "system:serviceaccount:" + untrustedNamespace + ":" + operatorServiceAccount,
				},
			},
		}
		Expect(k8sClient.Create(ctx, binding)).To(Succeed())
	})

	It("denies a tenant user creating a KeystoneService", func() {
		err := as(tenantUser).Create(ctx, newService(serviceName))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not a trusted creator"))
		Expect(err.Error()).To(ContainSubstring(tenantUser))
		Expect(err.Error()).To(ContainSubstring(webhookv1beta1.TrustedOperatorNamespacesEnv))
	})

	It("denies a tenant user creating a KeystoneEndpoint", func() {
		err := as(tenantUser).Create(ctx, newEndpoint(endpointName))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not a trusted creator"))
		Expect(err.Error()).To(ContainSubstring(tenantUser))
	})

	It("denies a tenant user updating a KeystoneService", func() {
		service := newService(serviceName)
		Expect(k8sClient.Create(ctx, service)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, service)

		tenant := as(tenantUser)
		Expect(tenant.Get(ctx, serviceName, service)).To(Succeed())
		service.Spec.ServiceDescription = "hijacked"
		err := tenant.Update(ctx, service)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not a trusted creator"))
	})

	It("denies a service account from an untrusted namespace", func() {
		err := as("system:serviceaccount:"+untrustedNamespace+":"+operatorServiceAccount).
			Create(ctx, newService(serviceName))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not a trusted creator"))
		Expect(err.Error()).To(ContainSubstring(untrustedNamespace))
	})

	It("allows a service account from a trusted operator namespace", func() {
		service := newService(serviceName)
		operator := as("system:serviceaccount:" + namespace + ":" + operatorServiceAccount)

		Expect(operator.Create(ctx, service)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, service)

		endpoint := newEndpoint(endpointName)
		Expect(operator.Create(ctx, endpoint)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, endpoint)
	})

	It("allows a cluster administrator", func() {
		service := newService(serviceName)
		Expect(k8sClient.Create(ctx, service)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, service)
	})
})
