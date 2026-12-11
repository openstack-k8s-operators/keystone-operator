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
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports

	rbacv1 "k8s.io/api/rbac/v1"
	k8s_errors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	webhookv1beta1 "github.com/openstack-k8s-operators/keystone-operator/internal/webhook/v1beta1"
)

// errUnexpectedAdmissionAcceptance marks a request the trust gate should have
// denied. It is a static error so the polling predicate below can wrap others.
var errUnexpectedAdmissionAcceptance = errors.New(
	"the request was accepted, want a webhook denial")

// This exercises the KeystoneService/KeystoneEndpoint/KeystoneApplicationCredential
// validating webhooks against a real API server, where the admission request
// carries the identity of the impersonated caller. It shows that a tenant who is
// allowed by RBAC to create these CRs in its own namespace is still rejected by
// the trust gate, while an operator ServiceAccount from a trusted namespace is
// accepted.
var _ = Describe("KeystoneService/KeystoneEndpoint/KeystoneApplicationCredential trusted creator admission", func() {
	const (
		tenantUser             = "tenant-user"
		untrustedNamespace     = "untrusted-namespace"
		operatorServiceAccount = "keystone-operator"

		// untrustedCreatorMarker is the invariant part of every webhook denial,
		// used to tell a webhook refusal apart from an RBAC refusal.
		untrustedCreatorMarker = "not a trusted creator"

		// rbacPropagationTimeout bounds the wait for the API server's authorizer
		// to pick up the RoleBinding created above. Its RBAC informer lags the
		// write, and until it catches up every impersonated request is answered
		// with Forbidden before admission is even consulted.
		rbacPropagationTimeout = 30 * time.Second
	)

	var (
		serviceName               types.NamespacedName
		endpointName              types.NamespacedName
		applicationCredentialName types.NamespacedName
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

	newApplicationCredential := func(name types.NamespacedName) *keystonev1.KeystoneApplicationCredential {
		return &keystonev1.KeystoneApplicationCredential{
			ObjectMeta: metav1.ObjectMeta{Name: name.Name, Namespace: name.Namespace},
			Spec: keystonev1.KeystoneApplicationCredentialSpec{
				Secret:           SecretName,
				PasswordSelector: "ServicePassword",
				UserName:         "nova",
				ExpirationDays:   30,
				GracePeriodDays:  7,
				Roles:            []string{"service"},
			},
		}
	}

	// isRBACForbidden reports whether err is the authorizer refusing the request,
	// as opposed to the validating webhook refusing it.
	isRBACForbidden := func(err error) bool {
		return k8s_errors.IsForbidden(err) &&
			!strings.Contains(err.Error(), untrustedCreatorMarker)
	}

	// expectWebhookDenial retries attempt until the request is answered by the
	// webhook instead of by the authorizer, and only then asserts that the answer
	// is our denial. The negative controls have to stay strict: an acceptance is
	// a failure, an RBAC Forbidden only means "not propagated yet", and a conflict
	// only means the request never reached admission — never a pass.
	expectWebhookDenial := func(attempt func() error, wantSubstrings ...string) {
		var lastErr error
		Eventually(func() error {
			lastErr = attempt()
			if lastErr == nil {
				return errUnexpectedAdmissionAcceptance
			}
			if isRBACForbidden(lastErr) {
				return fmt.Errorf("RBAC has not propagated yet: %w", lastErr)
			}
			// The controllers write status on these CRs, so an update built from a
			// stale read is answered with a conflict before admission runs.
			if k8s_errors.IsConflict(lastErr) {
				return fmt.Errorf("the object was modified while the request was built: %w", lastErr)
			}
			return nil
		}, rbacPropagationTimeout, interval).Should(Succeed(),
			"the impersonated request was never refused by the validating webhook")

		Expect(lastErr).To(HaveOccurred())
		Expect(lastErr.Error()).To(ContainSubstring(untrustedCreatorMarker))
		for _, want := range wantSubstrings {
			Expect(lastErr.Error()).To(ContainSubstring(want))
		}
	}

	// expectAllowed retries a request that has to succeed once the freshly
	// created RoleBinding has propagated to the authorizer.
	expectAllowed := func(attempt func() error) {
		Eventually(attempt, rbacPropagationTimeout, interval).Should(Succeed())
	}

	BeforeEach(func() {
		serviceName = types.NamespacedName{Name: "trust-gate-service", Namespace: namespace}
		endpointName = types.NamespacedName{Name: "trust-gate-endpoint", Namespace: namespace}
		applicationCredentialName = types.NamespacedName{
			Name: "trust-gate-application-credential", Namespace: namespace}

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
				Resources: []string{
					"keystoneservices",
					"keystoneendpoints",
					"keystoneapplicationcredentials",
				},
				Verbs: []string{"create", "update", "patch", "get", "list", "delete"},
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
		tenant := as(tenantUser)
		expectWebhookDenial(
			func() error { return tenant.Create(ctx, newService(serviceName)) },
			tenantUser, webhookv1beta1.TrustedOperatorNamespacesEnv)
	})

	It("denies a tenant user creating a KeystoneEndpoint", func() {
		tenant := as(tenantUser)
		expectWebhookDenial(
			func() error { return tenant.Create(ctx, newEndpoint(endpointName)) },
			tenantUser)
	})

	It("denies a tenant user updating a KeystoneService", func() {
		service := newService(serviceName)
		Expect(k8sClient.Create(ctx, service)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, service)

		tenant := as(tenantUser)
		service.Spec.ServiceDescription = "hijacked"
		expectWebhookDenial(
			func() error { return tenant.Update(ctx, service) },
			tenantUser)
	})

	It("denies a tenant user creating a KeystoneApplicationCredential", func() {
		tenant := as(tenantUser)
		expectWebhookDenial(
			func() error { return tenant.Create(ctx, newApplicationCredential(applicationCredentialName)) },
			tenantUser)
	})

	It("denies a tenant user updating a KeystoneApplicationCredential", func() {
		credential := newApplicationCredential(applicationCredentialName)
		Expect(k8sClient.Create(ctx, credential)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, credential)

		tenant := as(tenantUser)
		expectWebhookDenial(
			// Re-read on every attempt: the controller writes status on this CR, so
			// the object created above goes stale almost immediately.
			func() error {
				latest := &keystonev1.KeystoneApplicationCredential{}
				if err := k8sClient.Get(ctx, applicationCredentialName, latest); err != nil {
					return err
				}
				latest.Spec.ExpirationDays = 60
				return tenant.Update(ctx, latest)
			},
			tenantUser)
	})

	It("denies a service account from an untrusted namespace", func() {
		untrusted := as("system:serviceaccount:" + untrustedNamespace + ":" + operatorServiceAccount)
		expectWebhookDenial(
			func() error { return untrusted.Create(ctx, newService(serviceName)) },
			untrustedNamespace)
	})

	It("allows a service account from a trusted operator namespace", func() {
		service := newService(serviceName)
		operator := as("system:serviceaccount:" + namespace + ":" + operatorServiceAccount)

		expectAllowed(func() error { return operator.Create(ctx, service) })
		DeferCleanup(k8sClient.Delete, ctx, service)

		endpoint := newEndpoint(endpointName)
		expectAllowed(func() error { return operator.Create(ctx, endpoint) })
		DeferCleanup(k8sClient.Delete, ctx, endpoint)

		credential := newApplicationCredential(applicationCredentialName)
		expectAllowed(func() error { return operator.Create(ctx, credential) })
		DeferCleanup(k8sClient.Delete, ctx, credential)
	})

	It("allows a cluster administrator", func() {
		service := newService(serviceName)
		Expect(k8sClient.Create(ctx, service)).To(Succeed())
		DeferCleanup(k8sClient.Delete, ctx, service)
	})
})
