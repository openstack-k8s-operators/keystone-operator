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

package v1beta1

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	// TrustedOperatorNamespacesEnv is the name of the environment variable that
	// lists, as a comma separated value, the ADDITIONAL namespaces whose
	// ServiceAccounts are allowed to author the operator-internal Keystone CRs
	// (KeystoneService, KeystoneEndpoint). The operator's own namespace is
	// always trusted and does not need to be listed here.
	//
	// KeystoneService and KeystoneEndpoint are not user facing: they are
	// authored by the other openstack-k8s-operators controllers, which by
	// default run in the "openstack-operators" OLM install namespace. If the
	// operators of the openstack-k8s-operators family are installed in a
	// different namespace, that namespace MUST be added to this variable,
	// otherwise their KeystoneService/KeystoneEndpoint creations are rejected
	// by the validating admission webhook.
	TrustedOperatorNamespacesEnv = "TRUSTED_OPERATOR_NAMESPACES"

	// DefaultTrustedOperatorNamespace is the namespace assumed to be trusted
	// when TrustedOperatorNamespacesEnv is unset or empty. It is the OLM install
	// namespace of the openstack-k8s-operators family, where sibling operators
	// create KeystoneService and KeystoneEndpoint CRs via lib-common.
	DefaultTrustedOperatorNamespace = "openstack-operators"

	// defaultServiceAccountNamespaceFile is where the kubelet projects the
	// namespace of the running pod, which is the namespace the operator itself
	// runs in.
	defaultServiceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
)

// serviceAccountNamespaceFile is the file the operator namespace is read from.
// It is a variable so tests can point it at a fixture.
var serviceAccountNamespaceFile = defaultServiceAccountNamespaceFile

// operatorNamespaceCache caches the namespace the operator runs in. It is a
// pointer so that it can be reset wholesale without copying a sync.Once.
type operatorNamespaceCache struct {
	once  sync.Once
	value string
}

var operatorNamespace = &operatorNamespaceCache{}

var (
	// errUntrustedCreator is the static base of every rejection returned by
	// AuthorizeTrustedCreator.
	errUntrustedCreator = errors.New(
		"not a trusted creator of operator-internal Keystone resources")

	// clusterAdminUsers are the usernames that are always allowed to author the
	// operator-internal Keystone CRs regardless of their group membership. They
	// are the cluster admin identities of the platforms this operator runs on:
	//   - "kube:admin" is the legacy form of the OpenShift cluster admin,
	//   - "system:admin" is the cluster admin identity of a kubeadm/kind style
	//     cluster,
	//   - "kubeadmin" is the OpenShift OAuth cluster admin. It holds
	//     cluster-admin through a direct ClusterRoleBinding on the user, so it is
	//     the only cluster admin identity that is in no cluster admin group.
	clusterAdminUsers = []string{"kube:admin", "system:admin", "kubeadmin"}

	// clusterAdminGroups are the groups whose members are always allowed to
	// author the operator-internal Keystone CRs:
	//   - "system:cluster-admins" and "cluster-admins" are the OpenShift cluster
	//     admin groups,
	//   - "system:masters" is the implicit cluster root group of a
	//     kubeadm/kind style cluster (kind and envtest authenticate as a member
	//     of it, and it bypasses RBAC unconditionally, so admitting it costs
	//     nothing).
	clusterAdminGroups = []string{"system:cluster-admins", "cluster-admins", "system:masters"}

	// serviceAccountUsernameRE matches a ServiceAccount username and captures
	// the namespace it lives in.
	serviceAccountUsernameRE = regexp.MustCompile(`^system:serviceaccount:([^:]+):`)
)

// OperatorNamespace returns the namespace the operator itself runs in, read
// from the ServiceAccount namespace the kubelet projects into the pod. It
// returns an empty string when that cannot be determined, which is what happens
// outside a cluster (envtest, unit tests); an empty operator namespace never
// matches a ServiceAccount username, so the trust set is then exactly the
// configured one.
//
// A ServiceAccount in the operator's own namespace is by definition part of the
// control plane, so it is always trusted: with a stock `make deploy` the
// controller runs in the kustomize default namespace (keystone-operator-system)
// and must be able to author its own KeystoneService/KeystoneEndpoint children.
func OperatorNamespace() string {
	operatorNamespace.once.Do(func() {
		//nolint:gosec // the path is the kubelet projected ServiceAccount namespace
		namespace, err := os.ReadFile(serviceAccountNamespaceFile)
		if err != nil {
			return
		}
		operatorNamespace.value = strings.TrimSpace(string(namespace))
	})
	return operatorNamespace.value
}

// SetOperatorNamespaceFileForTest points the operator namespace lookup at path
// and forgets the cached value, so tests can simulate running inside a cluster.
// The returned function restores the previous state. It exists for tests only;
// production code never calls it.
func SetOperatorNamespaceFileForTest(path string) (restore func()) {
	previousPath := serviceAccountNamespaceFile
	serviceAccountNamespaceFile = path
	operatorNamespace = &operatorNamespaceCache{}

	return func() {
		serviceAccountNamespaceFile = previousPath
		operatorNamespace = &operatorNamespaceCache{}
	}
}

// TrustedOperatorNamespaces returns the ADDITIONAL namespaces whose
// ServiceAccounts are allowed to author the operator-internal Keystone CRs, on
// top of the operator's own namespace. It defaults to
// DefaultTrustedOperatorNamespace when TrustedOperatorNamespacesEnv is unset,
// empty, or holds no non-empty entries.
func TrustedOperatorNamespaces() []string {
	namespaces := make([]string, 0, 2)
	for _, namespace := range strings.Split(os.Getenv(TrustedOperatorNamespacesEnv), ",") {
		namespace = strings.TrimSpace(namespace)
		if namespace == "" || slices.Contains(namespaces, namespace) {
			continue
		}
		namespaces = append(namespaces, namespace)
	}
	if len(namespaces) == 0 {
		return []string{DefaultTrustedOperatorNamespace}
	}
	return namespaces
}

// AuthorizeTrustedCreator returns nil when the author of the admission request
// carried by ctx is allowed to create or update the operator-internal Keystone
// resource kind, and a non-nil, actionable error otherwise.
//
// The allowed authors are:
//   - the cluster admin usernames in clusterAdminUsers,
//   - the members of the cluster admin groups in clusterAdminGroups,
//   - ServiceAccounts living in the operator's own namespace,
//   - ServiceAccounts living in a namespace listed in the
//     TrustedOperatorNamespacesEnv environment variable (default:
//     DefaultTrustedOperatorNamespace).
//
// Any other user, including a tenant who can create arbitrary resources in its
// own namespace, is rejected. The call fails closed: when the admission request
// cannot be recovered from ctx the author is rejected.
func AuthorizeTrustedCreator(ctx context.Context, kind string) error {
	request, err := admission.RequestFromContext(ctx)
	if err != nil {
		return fmt.Errorf("%w: cannot determine the author of %s: %w",
			errUntrustedCreator, kind, err)
	}

	username := request.UserInfo.Username
	groups := request.UserInfo.Groups

	if slices.Contains(clusterAdminUsers, username) {
		return nil
	}
	for _, group := range groups {
		if slices.Contains(clusterAdminGroups, group) {
			return nil
		}
	}
	if match := serviceAccountUsernameRE.FindStringSubmatch(username); match != nil {
		serviceAccountNamespace := match[1]
		// A ServiceAccount in the operator's own namespace is part of the
		// control plane and is always trusted, whatever the environment says.
		if ownNamespace := OperatorNamespace(); ownNamespace != "" &&
			serviceAccountNamespace == ownNamespace {
			return nil
		}
		if slices.Contains(TrustedOperatorNamespaces(), serviceAccountNamespace) {
			return nil
		}
	}

	return fmt.Errorf(
		"%w: %s is an operator-internal resource that is written by the "+
			"openstack-k8s-operators controllers, not by users. User %q "+
			"(groups: %q) is not allowed to create or update it. Only cluster "+
			"administrators (users %s, or members of the groups %s), "+
			"ServiceAccounts in the operator's own namespace, and "+
			"ServiceAccounts in a namespace listed in the %s environment "+
			"variable (default %q) may do so; if the openstack-k8s-operators "+
			"controllers run in another namespace, add that namespace to %s",
		errUntrustedCreator, kind, username, groups,
		strings.Join(clusterAdminUsers, ", "),
		strings.Join(clusterAdminGroups, ", "),
		TrustedOperatorNamespacesEnv, DefaultTrustedOperatorNamespace,
		TrustedOperatorNamespacesEnv,
	)
}
