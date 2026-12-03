/*
Copyright 2024 The Kubernetes Authors.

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

package machinedeployment

import (
	"context"
	"fmt"
	"strconv"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	capiv1beta2 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers"
)

type Provider interface {
	Get(context.Context, string, string) (*capiv1beta2.MachineDeployment, error)
	List(context.Context, *metav1.LabelSelector) ([]*capiv1beta2.MachineDeployment, error)
	Update(context.Context, *capiv1beta2.MachineDeployment) error
	// CurrentMachineSetName returns the name of the MachineSet that matches the
	// MachineDeployment's current template, or an empty string if there is none.
	CurrentMachineSetName(context.Context, *capiv1beta2.MachineDeployment) (string, error)
}

type DefaultProvider struct {
	kubeClient client.Client
}

func NewDefaultProvider(_ context.Context, kubeClient client.Client) *DefaultProvider {
	return &DefaultProvider{
		kubeClient: kubeClient,
	}
}

func (p *DefaultProvider) Get(ctx context.Context, name string, namespace string) (*capiv1beta2.MachineDeployment, error) {
	machineDeployment := &capiv1beta2.MachineDeployment{}
	err := p.kubeClient.Get(ctx, client.ObjectKey{Name: name, Namespace: namespace}, machineDeployment)
	if err != nil {
		machineDeployment = nil
		return machineDeployment, fmt.Errorf("unable to get MachineDeployment %s in namespace %s: %w", name, namespace, err)
	}
	return machineDeployment, nil
}

func (p *DefaultProvider) List(ctx context.Context, selector *metav1.LabelSelector) ([]*capiv1beta2.MachineDeployment, error) {
	machineDeployments := []*capiv1beta2.MachineDeployment{}

	listOptions := []client.ListOption{
		client.MatchingLabels{
			providers.NodePoolMemberLabel: "",
		},
	}

	if selector != nil {
		sm, err := metav1.LabelSelectorAsSelector(selector)
		if err != nil {
			return machineDeployments, fmt.Errorf("unable to convert selector in MachineDeployment List: %w", err)
		}
		listOptions = append(listOptions, &client.ListOptions{LabelSelector: sm})
	}
	machineDeploymentList := &capiv1beta2.MachineDeploymentList{}
	err := p.kubeClient.List(ctx, machineDeploymentList, listOptions...)
	if err != nil {
		return nil, fmt.Errorf("unable to list MachineDeployments with selector: %w", err)
	}

	for _, m := range machineDeploymentList.Items {
		machineDeployments = append(machineDeployments, &m)
	}

	return machineDeployments, nil
}

func (p *DefaultProvider) Update(ctx context.Context, machineDeployment *capiv1beta2.MachineDeployment) error {
	err := p.kubeClient.Update(ctx, machineDeployment)
	if err != nil {
		return fmt.Errorf("unable to update MachineDeployment %q: %w", machineDeployment.Name, err)
	}

	return nil
}

// CurrentMachineSetName returns the MachineDeployment's MachineSet with the highest
// revision. Cluster API gives the MachineSet for the current template the next
// revision whenever the template changes, including when it reuses an older
// MachineSet on a rollback, so that MachineSet is the current one.
func (p *DefaultProvider) CurrentMachineSetName(ctx context.Context, machineDeployment *capiv1beta2.MachineDeployment) (string, error) {
	machineSetList := &capiv1beta2.MachineSetList{}
	err := p.kubeClient.List(ctx, machineSetList,
		client.InNamespace(machineDeployment.Namespace),
		client.MatchingLabels{capiv1beta2.MachineDeploymentNameLabel: machineDeployment.Name},
	)
	if err != nil {
		return "", fmt.Errorf("unable to list MachineSets for MachineDeployment %q: %w", machineDeployment.Name, err)
	}

	current := ""
	currentRevision := int64(-1)
	for _, ms := range machineSetList.Items {
		if !metav1.IsControlledBy(&ms, machineDeployment) {
			continue
		}
		revision, err := strconv.ParseInt(ms.Annotations[capiv1beta2.RevisionAnnotation], 10, 64)
		if err != nil {
			// Cluster API annotates a MachineSet as it creates it, so skip one we cannot place.
			continue
		}
		if revision > currentRevision {
			current, currentRevision = ms.Name, revision
		}
	}

	return current, nil
}
