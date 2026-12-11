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
// keystoneservicelog is for logging in the KeystoneService webhook.
var keystoneservicelog = logf.Log.WithName("keystoneservice-resource")

// SetupKeystoneServiceWebhookWithManager registers the webhook for KeystoneService in the manager.
func SetupKeystoneServiceWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr).For(&keystonev1beta1.KeystoneService{}).
		WithValidator(&KeystoneServiceCustomValidator{}).
		Complete()
}

// NOTE: The 'path' attribute must follow a specific pattern and should not be modified directly here.
// Modifying the path for an invalid path can cause API server errors; failing to locate the webhook.
// +kubebuilder:webhook:path=/validate-keystone-openstack-org-v1beta1-keystoneservice,mutating=false,failurePolicy=fail,sideEffects=None,groups=keystone.openstack.org,resources=keystoneservices,verbs=create;update,versions=v1beta1,name=vkeystoneservice-v1beta1.kb.io,admissionReviewVersions=v1

// KeystoneServiceCustomValidator struct is responsible for validating the KeystoneService resource
// when it is created, updated, or deleted.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
//
// +kubebuilder:object:generate=false
type KeystoneServiceCustomValidator struct{}

var _ webhook.CustomValidator = &KeystoneServiceCustomValidator{}

// ValidateCreate implements webhook.CustomValidator so a webhook will be registered for the type KeystoneService.
func (v *KeystoneServiceCustomValidator) ValidateCreate(ctx context.Context, obj runtime.Object) (admission.Warnings, error) {
	keystoneservice, ok := obj.(*keystonev1beta1.KeystoneService)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneService object but got %T", errUnexpectedObjectType, obj)
	}
	keystoneservicelog.Info("Validation for KeystoneService upon creation", "name", keystoneservice.GetName())

	if err := AuthorizeTrustedCreator(ctx, "KeystoneService"); err != nil {
		keystoneservicelog.Info("Rejected KeystoneService creation",
			"name", keystoneservice.GetName(),
			"namespace", keystoneservice.GetNamespace(),
			"reason", err.Error())
		return nil, err
	}

	return nil, nil
}

// ValidateUpdate implements webhook.CustomValidator so a webhook will be registered for the type KeystoneService.
func (v *KeystoneServiceCustomValidator) ValidateUpdate(ctx context.Context, _, newObj runtime.Object) (admission.Warnings, error) {
	keystoneservice, ok := newObj.(*keystonev1beta1.KeystoneService)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneService object for the newObj but got %T", errUnexpectedObjectType, newObj)
	}
	keystoneservicelog.Info("Validation for KeystoneService upon update", "name", keystoneservice.GetName())

	if err := AuthorizeTrustedCreator(ctx, "KeystoneService"); err != nil {
		keystoneservicelog.Info("Rejected KeystoneService update",
			"name", keystoneservice.GetName(),
			"namespace", keystoneservice.GetNamespace(),
			"reason", err.Error())
		return nil, err
	}

	return nil, nil
}

// ValidateDelete implements webhook.CustomValidator so a webhook will be registered for the type KeystoneService.
//
// Deletion is not gated: the controller has to be able to clean up after itself,
// and a rejected delete would leave a finalizer behind.
func (v *KeystoneServiceCustomValidator) ValidateDelete(_ context.Context, obj runtime.Object) (admission.Warnings, error) {
	keystoneservice, ok := obj.(*keystonev1beta1.KeystoneService)
	if !ok {
		return nil, fmt.Errorf("%w: expected a KeystoneService object but got %T", errUnexpectedObjectType, obj)
	}
	keystoneservicelog.Info("Validation for KeystoneService upon deletion", "name", keystoneservice.GetName())

	return nil, nil
}
