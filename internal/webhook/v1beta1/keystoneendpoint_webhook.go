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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	keystonev1beta1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
)

// nolint:unused
// keystoneendpointlog is for logging in the KeystoneEndpoint webhook.
var keystoneendpointlog = logf.Log.WithName("keystoneendpoint-resource")

// SetupKeystoneEndpointWebhookWithManager registers the webhook for KeystoneEndpoint in the manager.
func SetupKeystoneEndpointWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr).For(&keystonev1beta1.KeystoneEndpoint{}).
		WithValidator(&KeystoneEndpointCustomValidator{}).
		Complete()
}

// NOTE: The 'path' attribute must follow a specific pattern and should not be modified directly here.
// Modifying the path for an invalid path can cause API server errors; failing to locate the webhook.
// +kubebuilder:webhook:path=/validate-keystone-openstack-org-v1beta1-keystoneendpoint,mutating=false,failurePolicy=fail,sideEffects=None,groups=keystone.openstack.org,resources=keystoneendpoints,verbs=create;update,versions=v1beta1,name=vkeystoneendpoint-v1beta1.kb.io,admissionReviewVersions=v1

// KeystoneEndpointCustomValidator struct is responsible for validating the KeystoneEndpoint resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
//
// +kubebuilder:object:generate=false
type KeystoneEndpointCustomValidator struct{}

var _ webhook.CustomValidator = &KeystoneEndpointCustomValidator{}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type KeystoneEndpoint.
func (v *KeystoneEndpointCustomValidator) ValidateCreate(ctx context.Context, obj runtime.Object) (admission.Warnings, error) {
	keystoneendpoint, ok := obj.(*keystonev1beta1.KeystoneEndpoint)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneEndpoint object but got %T", errUnexpectedObjectType, obj)
	}
	keystoneendpointlog.Info("Validation for KeystoneEndpoint upon creation", "name", keystoneendpoint.GetName())

	if err := AuthorizeTrustedCreator(ctx, "KeystoneEndpoint"); err != nil {
		keystoneendpointlog.Info("Rejected KeystoneEndpoint creation",
			"name", keystoneendpoint.GetName(),
			"namespace", keystoneendpoint.GetNamespace(),
			"reason", err.Error())
		return nil, err
	}

	return nil, nil
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type KeystoneEndpoint.
func (v *KeystoneEndpointCustomValidator) ValidateUpdate(ctx context.Context, _, newObj runtime.Object) (admission.Warnings, error) {
	keystoneendpoint, ok := newObj.(*keystonev1beta1.KeystoneEndpoint)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneEndpoint object for the newObj but got %T", errUnexpectedObjectType, newObj)
	}
	keystoneendpointlog.Info("Validation for KeystoneEndpoint upon update", "name", keystoneendpoint.GetName())

	if err := AuthorizeTrustedCreator(ctx, "KeystoneEndpoint"); err != nil {
		keystoneendpointlog.Info("Rejected KeystoneEndpoint update",
			"name", keystoneendpoint.GetName(),
			"namespace", keystoneendpoint.GetNamespace(),
			"reason", err.Error())
		return nil, err
	}

	return nil, nil
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type KeystoneEndpoint.
//
// Deletion is not gated: the controller has to be able to clean up after itself,
// and a rejected delete would leave a finalizer behind.
func (v *KeystoneEndpointCustomValidator) ValidateDelete(_ context.Context, obj runtime.Object) (admission.Warnings, error) {
	keystoneendpoint, ok := obj.(*keystonev1beta1.KeystoneEndpoint)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneEndpoint object but got %T", errUnexpectedObjectType, obj)
	}
	keystoneendpointlog.Info("Validation for KeystoneEndpoint upon deletion", "name", keystoneendpoint.GetName())

	return nil, nil
}
