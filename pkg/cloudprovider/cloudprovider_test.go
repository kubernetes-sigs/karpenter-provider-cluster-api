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

package cloudprovider

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	capiv1beta2 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/apis/v1alpha1"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers/machine"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers/machinedeployment"
	karpv1 "sigs.k8s.io/karpenter/pkg/apis/v1"
)

var randsrc *rand.Rand

func init() {
	randsrc = rand.New(rand.NewSource(time.Now().UnixNano()))
}

func eventuallyDeleteAllOf(cl client.Client, obj client.Object, ls client.ObjectList) {
	Expect(cl.DeleteAllOf(context.Background(), obj, client.InNamespace(testNamespace))).To(Succeed())
	Eventually(func() client.ObjectList {
		Expect(cl.List(context.Background(), ls, client.InNamespace(testNamespace))).To(Succeed())
		return ls
	}).Should(HaveField("Items", HaveLen(0)))
}

// Interface tests - CloudProvider public methods (alphabetical order)

var _ = Describe("CloudProvider.Create method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("returns an error when the NodeClaim is nil", func() {
		nodeClaim, err := provider.Create(context.Background(), nil)
		Expect(err).To(MatchError(fmt.Errorf("cannot satisfy create, NodeClaim is nil")))
		Expect(nodeClaim).To(BeNil())
	})

	It("returns an error when the NodeClass reference is not found", func() {
		nodeClaim := &karpv1.NodeClaim{}
		nodeClaim.Name = "TestNodeClaim"
		nodeClaim.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: "Does-Not-Exist",
		}
		createdNodeClaim, err := provider.Create(context.Background(), nodeClaim)
		Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf("cannot satisfy create, unable to resolve NodeClass from NodeClaim %q:", nodeClaim.Name))))
		Expect(createdNodeClaim).To(BeNil())

	})
})

var _ = Describe("CloudProvider.Delete method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
	})

	It("returns an error when the NodeClaim does not have a provider ID", func() {
		nodeClaim := karpv1.NodeClaim{}
		nodeClaim.Name = "some-node-claim"
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("NodeClaim %q does not have a provider ID or Machine annotations, cannot delete", nodeClaim.Name)))
	})

	It("returns an error when the referenced Machine is not found", func() {
		nodeClaim := karpv1.NodeClaim{
			Status: karpv1.NodeClaimStatus{
				ProviderID: "clusterapi://some-provider-id",
			},
		}
		nodeClaim.Name = "some-node-claim"
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("unable to find Machine with provider ID %q to Delete NodeClaim %q", nodeClaim.Status.ProviderID, nodeClaim.Name)))
	})

	It("returns an error when the owner MachineDeployment is not found", func() {
		mdName := "non-existent-md"
		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = mdName
		providerID := machine.Spec.ProviderID
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim := karpv1.NodeClaim{
			Status: karpv1.NodeClaimStatus{
				ProviderID: providerID,
			},
		}
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(ContainSubstring(fmt.Sprintf("unable to delete NodeClaim %q, cannot find an owner MachineDeployment for Machine %q", nodeClaim.Name, machine.Name))))
	})

	It("returns an error when the owner MachineDeployment has nil replicas", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		providerID := machine.Spec.ProviderID
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim := karpv1.NodeClaim{
			Status: karpv1.NodeClaimStatus{
				ProviderID: providerID,
			},
		}
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("unable to delete NodeClaim %q, MachineDeployment %q has nil replicas", nodeClaim.Name, machineDeployment.Name)))
	})

	It("returns an error when the owner MachineDeployment is at zero replicas", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Spec.Replicas = ptr.To(int32(0))
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		providerID := machine.Spec.ProviderID
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim := karpv1.NodeClaim{
			Status: karpv1.NodeClaimStatus{
				ProviderID: providerID,
			},
		}
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("unable to delete NodeClaim %q, MachineDeployment %q is already at zero replicas", nodeClaim.Name, machineDeployment.Name)))
	})

	It("annotates the correct Machine and reduces replicas", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Spec.Replicas = ptr.To(int32(2))
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		providerID := machine.Spec.ProviderID
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		machine = newMachine("m-2", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim := karpv1.NodeClaim{
			Status: karpv1.NodeClaimStatus{
				ProviderID: providerID,
			},
		}
		err := provider.Delete(context.Background(), &nodeClaim)
		Expect(err).ToNot(HaveOccurred())

		Eventually(func() map[string]string {
			m, err := provider.machineProvider.GetByProviderID(context.Background(), providerID)
			Expect(err).ToNot(HaveOccurred())
			return m.GetAnnotations()
		}).Should(HaveKey(capiv1beta2.DeleteMachineAnnotation))

		Eventually(func() *capiv1beta2.MachineDeployment {
			md, err := provider.machineDeploymentProvider.Get(context.Background(), machineDeployment.Name, machineDeployment.Namespace)
			Expect(err).ToNot(HaveOccurred())
			return md
		}).Should(HaveField("Spec", HaveField("Replicas", ptr.To(int32(1)))))
	})
})

var _ = Describe("CloudProvider.Get method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
	})

	It("returns an error when no provider ID is supplied", func() {
		nodeClaim, err := provider.Get(context.Background(), "")
		Expect(err).To(MatchError(fmt.Errorf("no providerID supplied to Get, cannot continue")))
		Expect(nodeClaim).To(BeNil())
	})

	It("returns error when the Machine is not present", func() {
		nodeClaim, err := provider.Get(context.Background(), "clusterapi://the-wrong-provider-id")
		Expect(err).To(MatchError(fmt.Errorf("cannot find Machine with provider ID %q", "clusterapi://the-wrong-provider-id")))
		Expect(nodeClaim).To(BeNil())
	})

	It("returns a NodeClaim when the Machine is present", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey:    "4",
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		providerID := machine.Spec.ProviderID
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		machine = newMachine("m-2", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim, err := provider.Get(context.Background(), providerID)
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClaim).ToNot(BeNil())
		Expect(nodeClaim.Status).Should(HaveField("ProviderID", providerID))
	})
})

var _ = Describe("CloudProvider.GetInstanceTypes method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &karpv1.NodePool{}, &karpv1.NodePoolList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("returns an error when NodePool is not supplied", func() {
		instanceTypes, err := provider.GetInstanceTypes(context.Background(), nil)
		Expect(err).To(MatchError(fmt.Errorf("node pool reference is nil, no way to proceed")))
		Expect(instanceTypes).To(HaveLen(0))
	})

	It("returns an error when the NodeClass reference is not found", func() {
		nodePool := karpv1.NodePool{}
		nodePool.Spec.Template.Spec.NodeClassRef = nil

		instanceTypes, err := provider.GetInstanceTypes(context.Background(), &nodePool)
		Expect(err).To(MatchError(fmt.Errorf("node class reference is nil, no way to proceed")))
		Expect(instanceTypes).To(HaveLen(0))
	})

	It("returns the expected number of instance types when mixed MachineDeployments are available", func() {
		nodeClass := &v1alpha1.ClusterAPINodeClass{}
		nodeClass.Name = "default"
		Expect(cl.Create(context.Background(), nodeClass)).To(Succeed())

		nodePool := karpv1.NodePool{}
		nodePool.Spec.Template.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: nodeClass.Name,
		}

		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey:    "4",
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machineDeployment = newMachineDeployment("md-2", "other-cluster", false)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		instanceTypes, err := provider.GetInstanceTypes(context.Background(), &nodePool)

		Expect(err).ToNot(HaveOccurred())
		Expect(instanceTypes).To(HaveLen(1))
	})
})

var _ = Describe("CloudProvider.IsDrifted method", func() {
	var provider *CloudProvider
	var machineDeployment *capiv1beta2.MachineDeployment

	// createNodeClaim creates a NodeClass with the given upgrade manager, and a
	// Machine in the given MachineSet, and returns a NodeClaim for that Machine.
	createNodeClaim := func(upgradeManager v1alpha1.UpgradeManager, machineSetName string) *karpv1.NodeClaim {
		nodeClass := &v1alpha1.ClusterAPINodeClass{}
		nodeClass.Name = "default"
		if upgradeManager != "" {
			nodeClass.Spec.Upgrades = &v1alpha1.UpgradesSpec{ManagedBy: upgradeManager}
		}
		Expect(cl.Create(context.Background(), nodeClass)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		if machineSetName != "" {
			machine.GetLabels()[capiv1beta2.MachineSetNameLabel] = machineSetName
		}
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim := &karpv1.NodeClaim{}
		nodeClaim.Name = "nodeclaim-1"
		nodeClaim.Spec.NodeClassRef = &karpv1.NodeClassReference{Name: nodeClass.Name}
		nodeClaim.Status.ProviderID = machine.Spec.ProviderID
		return nodeClaim
	}

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)

		machineDeployment = newMachineDeployment("md-1", "test-cluster", true)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())
		Expect(cl.Create(context.Background(), newMachineSet("ms-old", machineDeployment, "1"))).To(Succeed())
		Expect(cl.Create(context.Background(), newMachineSet("ms-new", machineDeployment, "2"))).To(Succeed())
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineSet{}, &capiv1beta2.MachineSetList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("does not report drift when upgrades are left to Cluster API by default", func() {
		nodeClaim := createNodeClaim("", "ms-old")
		reason, err := provider.IsDrifted(context.Background(), nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(reason).To(BeEmpty())
	})

	It("does not report drift when upgrades are managed by Cluster API", func() {
		nodeClaim := createNodeClaim(v1alpha1.UpgradeManagerClusterAPI, "ms-old")
		reason, err := provider.IsDrifted(context.Background(), nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(reason).To(BeEmpty())
	})

	It("reports drift when upgrades are managed by Karpenter and the Machine is in an old MachineSet", func() {
		nodeClaim := createNodeClaim(v1alpha1.UpgradeManagerKarpenter, "ms-old")
		reason, err := provider.IsDrifted(context.Background(), nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(reason).To(Equal(MachineSetDrifted))
	})

	It("does not report drift when upgrades are managed by Karpenter and the Machine is in the current MachineSet", func() {
		nodeClaim := createNodeClaim(v1alpha1.UpgradeManagerKarpenter, "ms-new")
		reason, err := provider.IsDrifted(context.Background(), nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(reason).To(BeEmpty())
	})

	It("does not report drift when the Machine has no MachineSet", func() {
		nodeClaim := createNodeClaim(v1alpha1.UpgradeManagerKarpenter, "")
		reason, err := provider.IsDrifted(context.Background(), nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(reason).To(BeEmpty())
	})
})

var _ = Describe("CloudProvider.List method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
	})

	It("returns an empty list when no Machines are present", func() {
		nodeClaims, err := provider.List(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClaims).To(HaveLen(0))
	})

	It("returns the correct size list when only participating Machines are present", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey:    "4",
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaims, err := provider.List(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClaims).To(HaveLen(1))
	})

	It("returns the correct size list when participating and non-participating Machines are present", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey:    "4",
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		machine = newMachine("m-2", "test-cluster", false)
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaims, err := provider.List(context.Background())
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClaims).To(HaveLen(1))
	})
})

// Implementation tests - Private methods and helper functions (alphabetical order)

var _ = Describe("CloudProvider.findInstanceTypesForNodeClass method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, nil, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("returns an error when NodeClass is nil", func() {
		instanceTypes, err := provider.findInstanceTypesForNodeClass(context.Background(), nil)
		Expect(err).To(MatchError(fmt.Errorf("unable to find instance types for nil NodeClass")))
		Expect(instanceTypes).To(HaveLen(0))
	})
})

var _ = Describe("CloudProvider.machineToNodeClaim method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &capiv1beta2.Machine{}, &capiv1beta2.MachineList{})
		eventuallyDeleteAllOf(cl, &capiv1beta2.MachineDeployment{}, &capiv1beta2.MachineDeploymentList{})
	})

	It("returns the proper capacity information in the NodeClaim", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey:    "4",
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim, err := provider.machineToNodeClaim(context.Background(), machine)
		Expect(err).ToNot(HaveOccurred())

		cpu := resource.MustParse("4")
		Expect(nodeClaim.Status.Capacity).Should(HaveKeyWithValue(corev1.ResourceCPU, cpu))
		memory := resource.MustParse("16777220Ki")
		Expect(nodeClaim.Status.Capacity).Should(HaveKeyWithValue(corev1.ResourceMemory, memory))
	})

	It("returns an error when the cpu annotation is not on the MachineDeployment", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			memoryKey: "16777220Ki",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim, err := provider.machineToNodeClaim(context.Background(), machine)
		Expect(nodeClaim).To(BeNil())
		Expect(err).To(MatchError(fmt.Errorf("unable to convert Machine %q to a NodeClaim, no cpu capacity found on MachineDeployment %q", machine.Name, machineDeployment.Name)))
	})

	It("returns an error when the memory annotation is not on the MachineDeployment", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		annotations := map[string]string{
			cpuKey: "4",
		}
		machineDeployment.SetAnnotations(annotations)
		Expect(cl.Create(context.Background(), machineDeployment)).To(Succeed())

		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = machineDeployment.Name
		Expect(cl.Create(context.Background(), machine)).To(Succeed())

		nodeClaim, err := provider.machineToNodeClaim(context.Background(), machine)
		Expect(nodeClaim).To(BeNil())
		Expect(err).To(MatchError(fmt.Errorf("unable to convert Machine %q to a NodeClaim, no memory capacity found on MachineDeployment %q", machine.Name, machineDeployment.Name)))
	})

	It("returns an error when the MachineDeployment label is not present", func() {
		machine := newMachine("m-1", "test-cluster", true)
		Expect(cl.Create(context.Background(), machine)).To(Succeed())
		nodeClaim, err := provider.machineToNodeClaim(context.Background(), machine)
		Expect(nodeClaim).To(BeNil())
		Expect(err).Should(MatchError(ContainSubstring(fmt.Sprintf("unable to convert Machine %q to a NodeClaim, cannot find MachineDeployment:", machine.Name))))
	})

	It("returns a not found error when the MachineDeployment is not found", func() {
		machine := newMachine("m-1", "test-cluster", true)
		machine.GetLabels()[capiv1beta2.MachineDeploymentNameLabel] = "md-1"
		Expect(cl.Create(context.Background(), machine)).To(Succeed())
		nodeClaim, err := provider.machineToNodeClaim(context.Background(), machine)
		Expect(nodeClaim).To(BeNil())
		Expect(err).To(MatchError(errors.IsNotFound, "IsNotFound"))
	})
})

var _ = Describe("CloudProvider.resolveNodeClassFromNodeClaim method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("returns an error when NodeClaim is nil", func() {
		nodeClass, err := provider.resolveNodeClassFromNodeClaim(context.Background(), nil)
		Expect(err).To(MatchError(fmt.Errorf("NodeClaim is nil, cannot resolve NodeClass")))
		Expect(nodeClass).To(BeNil())
	})

	It("returns an error when no NodeClass reference is found", func() {
		nodeClaim := karpv1.NodeClaim{}
		nodeClaim.Spec.NodeClassRef = nil
		nodeClaim.Name = "test-pool"

		nodeClass, err := provider.resolveNodeClassFromNodeClaim(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("NodeClass reference is nil for NodeClaim %q, cannot resolve NodeClass", nodeClaim.Name)))
		Expect(nodeClass).To(BeNil())
	})

	It("returns an error when NodeClass name reference is empty", func() {
		nodeClaim := karpv1.NodeClaim{}
		nodeClaim.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: "",
		}

		nodeClass, err := provider.resolveNodeClassFromNodeClaim(context.Background(), &nodeClaim)
		Expect(err).To(MatchError(fmt.Errorf("NodeClass reference name is empty for NodeClaim %q, cannot resolve NodeClass", nodeClaim.Name)))
		Expect(nodeClass).To(BeNil())
	})

	It("returns a NodeClass when present", func() {
		nodeClass := &v1alpha1.ClusterAPINodeClass{}
		nodeClass.Name = "default"
		Expect(cl.Create(context.Background(), nodeClass)).To(Succeed())

		nodeClaim := karpv1.NodeClaim{}
		nodeClaim.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: nodeClass.Name,
		}

		nodeClass, err := provider.resolveNodeClassFromNodeClaim(context.Background(), &nodeClaim)
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClass).ToNot(BeNil())
	})
})

var _ = Describe("CloudProvider.resolveNodeClassFromNodePool method", func() {
	var provider *CloudProvider

	BeforeEach(func() {
		machineProvider := machine.NewDefaultProvider(context.Background(), cl)
		machineDeploymentProvider := machinedeployment.NewDefaultProvider(context.Background(), cl)
		provider = NewCloudProvider(context.Background(), cl, machineProvider, machineDeploymentProvider)
	})

	AfterEach(func() {
		eventuallyDeleteAllOf(cl, &v1alpha1.ClusterAPINodeClass{}, &v1alpha1.ClusterAPINodeClassList{})
	})

	It("returns an error when NodePool is nil", func() {
		nodeClass, err := provider.resolveNodeClassFromNodePool(context.Background(), nil)
		Expect(err).To(MatchError(fmt.Errorf("NodePool is nil, cannot resolve NodeClass")))
		Expect(nodeClass).To(BeNil())
	})

	It("returns an error when no NodeClass reference is found", func() {
		nodePool := karpv1.NodePool{}
		nodePool.Spec.Template.Spec.NodeClassRef = nil

		nodeClass, err := provider.resolveNodeClassFromNodePool(context.Background(), &nodePool)
		Expect(err).To(MatchError(fmt.Errorf("node class reference is nil, no way to proceed")))
		Expect(nodeClass).To(BeNil())
	})

	It("returns an error when NodeClass name reference is empty", func() {
		nodePool := karpv1.NodePool{}
		nodePool.Spec.Template.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: "",
		}

		nodeClass, err := provider.resolveNodeClassFromNodePool(context.Background(), &nodePool)
		Expect(err).To(MatchError(fmt.Errorf("node class reference name is empty, no way to proceed")))
		Expect(nodeClass).To(BeNil())
	})

	It("returns a NodeClass when present", func() {
		nodeClass := &v1alpha1.ClusterAPINodeClass{}
		nodeClass.Name = "default"
		Expect(cl.Create(context.Background(), nodeClass)).To(Succeed())

		nodePool := karpv1.NodePool{}
		nodePool.Spec.Template.Spec.NodeClassRef = &karpv1.NodeClassReference{
			Name: nodeClass.Name,
		}

		nodeClass, err := provider.resolveNodeClassFromNodePool(context.Background(), &nodePool)
		Expect(err).ToNot(HaveOccurred())
		Expect(nodeClass).ToNot(BeNil())
	})
})

var _ = Describe("machineDeploymentToInstanceType function", func() {
	It("adds capacity resources from scale from zero annotations", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Annotations = map[string]string{
			cpuKey:      "1",
			memoryKey:   "16Gi",
			gpuCountKey: "1",
			gpuTypeKey:  "nvidia.com/gpu",
		}

		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Capacity).Should(HaveKeyWithValue(corev1.ResourceCPU, resource.MustParse("1")))
		Expect(instanceType.Capacity).Should(HaveKeyWithValue(corev1.ResourceMemory, resource.MustParse("16Gi")))
		Expect(instanceType.Capacity).Should(HaveKeyWithValue(corev1.ResourceName("nvidia.com/gpu"), resource.MustParse("1")))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds nothing to requirements when no managed labels or scale from zero annotations are present", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Spec.Template.Labels = map[string]string{}
		instanceType := machineDeploymentToInstanceType(machineDeployment)

		Expect(instanceType.Requirements).To(HaveLen(0))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds labels to the requirements from the Cluster API propagation rules", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Spec.Template.Labels = map[string]string{
			providers.NodePoolMemberLabel:                              "1",
			"node-restriction.kubernetes.io/some-thing":                "2",
			"prefixed.node-restriction.kubernetes.io/some-other-thing": "3",
			"node.cluster.x-k8s.io/another-thing":                      "4",
			"prefixed.node.cluster.x-k8s.io/another-thing":             "5",
			// the following should NOT propagate
			"my.special.label/should-not-propagate":         "bar",
			"prefixed.node-role.kubernetes.io/no-propagate": "special-role",
		}

		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Requirements).To(HaveLen(5))
		Expect(instanceType.Requirements).Should(HaveKey(providers.NodePoolMemberLabel))
		Expect(instanceType.Requirements).Should(HaveKey("node-restriction.kubernetes.io/some-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("prefixed.node-restriction.kubernetes.io/some-other-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("node.cluster.x-k8s.io/another-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("prefixed.node.cluster.x-k8s.io/another-thing"))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds labels to the requirements from the scale from zero annotations", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Annotations = map[string]string{
			labelsKey:          fmt.Sprintf("%s=east,%s=big", corev1.LabelTopologyZone, InstanceSizeLabelKey),
			"some-other-label": "stuff!",
		}

		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Requirements).To(HaveLen(2))
		Expect(instanceType.Requirements).Should(HaveKey(corev1.LabelTopologyZone))
		Expect(instanceType.Requirements).Should(HaveKey(InstanceSizeLabelKey))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds labels to the requirements from the propagation rules and the scale from zero annotations", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Annotations = map[string]string{
			labelsKey:          fmt.Sprintf("%s=east,%s=big", corev1.LabelTopologyZone, InstanceSizeLabelKey),
			"some-other-label": "stuff!",
		}
		machineDeployment.Spec.Template.Labels = map[string]string{
			providers.NodePoolMemberLabel:                              "1",
			"node-restriction.kubernetes.io/some-thing":                "2",
			"prefixed.node-restriction.kubernetes.io/some-other-thing": "3",
			"node.cluster.x-k8s.io/another-thing":                      "4",
			"prefixed.node.cluster.x-k8s.io/another-thing":             "5",
			// the following should NOT propagate
			"my.special.label/should-not-propagate":         "bar",
			"prefixed.node-role.kubernetes.io/no-propagate": "special-role",
		}

		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Requirements).To(HaveLen(7))
		Expect(instanceType.Requirements).Should(HaveKey(corev1.LabelTopologyZone))
		Expect(instanceType.Requirements).Should(HaveKey(InstanceSizeLabelKey))
		Expect(instanceType.Requirements).Should(HaveKey(providers.NodePoolMemberLabel))
		Expect(instanceType.Requirements).Should(HaveKey("node-restriction.kubernetes.io/some-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("prefixed.node-restriction.kubernetes.io/some-other-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("node.cluster.x-k8s.io/another-thing"))
		Expect(instanceType.Requirements).Should(HaveKey("prefixed.node.cluster.x-k8s.io/another-thing"))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds a single available on-demand offering with price 0 and empty zone", func() {
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Offerings).To(HaveLen(1))
		offering := instanceType.Offerings[0]
		Expect(offering).To(HaveField("Price", 0.0))
		Expect(offering).To(HaveField("Available", true))
		Expect(offering.Requirements).Should(HaveKey(karpv1.CapacityTypeLabelKey))
		Expect(offering.Requirements[karpv1.CapacityTypeLabelKey].Values()).Should(ContainElement(karpv1.CapacityTypeOnDemand))
		Expect(offering.Requirements).Should(HaveKey(corev1.LabelTopologyZone))
		Expect(offering.Requirements[corev1.LabelTopologyZone].Values()).Should(ContainElement(""))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})

	It("adds the correct zone to offering when the well known zone label is present", func() {
		zone := "east"
		machineDeployment := newMachineDeployment("md-1", "test-cluster", true)
		machineDeployment.Annotations = map[string]string{
			// we need to add the zone label to the scale from zero annotations due to the capi metadata propagation rules
			labelsKey: fmt.Sprintf("%s=%s", corev1.LabelTopologyZone, zone),
		}
		instanceType := machineDeploymentToInstanceType(machineDeployment)
		Expect(instanceType.Offerings).To(HaveLen(1))
		offering := instanceType.Offerings[0]
		Expect(offering.Requirements).Should(HaveKey(corev1.LabelTopologyZone))
		Expect(offering.Requirements[corev1.LabelTopologyZone].Values()).Should(ContainElement(zone))
		Expect(instanceType.MachineDeploymentName).To(Equal(machineDeployment.Name))
	})
})

var _ = Describe("isBelowMaxSize function", func() {
	It("returns false when MachineDeployment is nil", func() {
		Expect(isBelowMaxSize(nil)).To(BeFalse())
	})

	It("returns true when no max size annotation is present", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(5))
		Expect(isBelowMaxSize(md)).To(BeTrue())
	})

	It("returns true when replicas are below max size", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(3))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		Expect(isBelowMaxSize(md)).To(BeTrue())
	})

	It("returns false when replicas equal max size", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(10))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		Expect(isBelowMaxSize(md)).To(BeFalse())
	})

	It("returns false when replicas exceed max size", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(12))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		Expect(isBelowMaxSize(md)).To(BeFalse())
	})

	It("returns true when max size annotation is not a valid integer", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(5))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "not-a-number",
		}
		Expect(isBelowMaxSize(md)).To(BeTrue())
	})

	It("returns true when replicas is nil (defaults to 0)", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = nil
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		Expect(isBelowMaxSize(md)).To(BeTrue())
	})

	It("returns false when max size is 0", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(0))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "0",
		}
		Expect(isBelowMaxSize(md)).To(BeFalse())
	})
})

var _ = Describe("machineDeploymentToInstanceType max size behavior", func() {
	It("sets offering Available to false when replicas are at max size", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(10))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		instanceType := machineDeploymentToInstanceType(md)
		Expect(instanceType.Offerings).To(HaveLen(1))
		Expect(instanceType.Offerings[0]).To(HaveField("Available", false))
	})

	It("sets offering Available to true when replicas are below max size", func() {
		md := newMachineDeployment("md-1", "test-cluster", true)
		md.Spec.Replicas = ptr.To(int32(3))
		md.Annotations = map[string]string{
			capiv1beta2.AutoscalerMaxSizeAnnotation: "10",
		}
		instanceType := machineDeploymentToInstanceType(md)
		Expect(instanceType.Offerings).To(HaveLen(1))
		Expect(instanceType.Offerings[0]).To(HaveField("Available", true))
	})
})

func newMachine(machineName string, clusterName string, karpenterMember bool) *capiv1beta2.Machine {
	machine := &capiv1beta2.Machine{}
	machine.SetName(machineName)
	machine.SetNamespace(testNamespace)
	if karpenterMember {
		labels := map[string]string{}
		labels[providers.NodePoolMemberLabel] = ""
		machine.SetLabels(labels)
	}
	machine.Spec.ClusterName = clusterName
	providerID := fmt.Sprintf("clusterapi://mock-%d\n", randsrc.Uint32())
	machine.Spec.ProviderID = providerID
	machine.Spec.Bootstrap = capiv1beta2.Bootstrap{DataSecretName: ptr.To("bootstrap-data")}
	machine.Spec.InfrastructureRef = capiv1beta2.ContractVersionedObjectReference{
		APIGroup: "infrastructure.cluster.x-k8s.io", Kind: "DockerMachine", Name: machineName,
	}
	return machine
}

func newMachineDeployment(name string, clusterName string, karpenterMember bool) *capiv1beta2.MachineDeployment {
	machineDeployment := &capiv1beta2.MachineDeployment{}
	machineDeployment.SetName(name)
	machineDeployment.SetNamespace(testNamespace)
	if karpenterMember {
		labels := map[string]string{}
		labels[providers.NodePoolMemberLabel] = ""
		machineDeployment.SetLabels(labels)
	}
	machineDeployment.Spec.ClusterName = clusterName
	machineDeployment.Spec.Template.Spec.ClusterName = clusterName
	machineDeployment.Spec.Selector = metav1.LabelSelector{MatchLabels: map[string]string{capiv1beta2.MachineDeploymentNameLabel: name}}
	machineDeployment.Spec.Template.Spec.Bootstrap = capiv1beta2.Bootstrap{DataSecretName: ptr.To("bootstrap-data")}
	machineDeployment.Spec.Template.Spec.InfrastructureRef = capiv1beta2.ContractVersionedObjectReference{
		APIGroup: "infrastructure.cluster.x-k8s.io", Kind: "DockerMachineTemplate", Name: name,
	}
	return machineDeployment
}

func newMachineSet(name string, machineDeployment *capiv1beta2.MachineDeployment, revision string) *capiv1beta2.MachineSet {
	machineSet := &capiv1beta2.MachineSet{}
	machineSet.SetName(name)
	machineSet.SetNamespace(machineDeployment.Namespace)
	machineSet.SetLabels(map[string]string{capiv1beta2.MachineDeploymentNameLabel: machineDeployment.Name})
	machineSet.SetAnnotations(map[string]string{capiv1beta2.RevisionAnnotation: revision})
	machineSet.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(machineDeployment, capiv1beta2.GroupVersion.WithKind("MachineDeployment"))})
	machineSet.Spec.ClusterName = machineDeployment.Spec.ClusterName
	machineSet.Spec.Template.Spec.ClusterName = machineDeployment.Spec.ClusterName
	machineSet.Spec.Selector = metav1.LabelSelector{MatchLabels: map[string]string{capiv1beta2.MachineDeploymentNameLabel: machineDeployment.Name}}
	machineSet.Spec.Template.Spec.Bootstrap = capiv1beta2.Bootstrap{DataSecretName: ptr.To("bootstrap-data")}
	machineSet.Spec.Template.Spec.InfrastructureRef = capiv1beta2.ContractVersionedObjectReference{
		APIGroup: "infrastructure.cluster.x-k8s.io", Kind: "DockerMachineTemplate", Name: name,
	}
	return machineSet
}
