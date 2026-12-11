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

	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	// TrustedOperatorNamespacesEnv is the name of the environment variable that
	// lists, as a comma separated value, the namespaces whose ServiceAccounts
	// are allowed to author the operator-internal Keystone CRs
	// (KeystoneService, KeystoneEndpoint).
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
)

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

// TrustedOperatorNamespaces returns the namespaces whose ServiceAccounts are
// allowed to author the operator-internal Keystone CRs. It defaults to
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
		if slices.Contains(TrustedOperatorNamespaces(), match[1]) {
			return nil
		}
	}

	return fmt.Errorf(
		"%w: %s is an operator-internal resource that is written by the "+
			"openstack-k8s-operators controllers, not by users. User %q "+
			"(groups: %q) is not allowed to create or update it. Only cluster "+
			"administrators (users %s, or members of the groups %s) and "+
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
