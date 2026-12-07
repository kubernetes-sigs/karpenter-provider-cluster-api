/*
Copyright 2026 The Kubernetes Authors.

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

package adoption_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2/textlogger"
	clocktesting "k8s.io/utils/clock/testing"
	capiv1beta2 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	_ "sigs.k8s.io/karpenter/pkg/apis"

	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/apis/v1alpha1"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/controllers/machine/adoption"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers/machine"
	"sigs.k8s.io/karpenter-provider-cluster-api/pkg/providers/machinedeployment"
)

const (
	testNamespace = "karpenter-cluster-api"
)

var ctx context.Context
var cfg *rest.Config
var cl client.Client
var testEnv *envtest.Environment
var testScheme *runtime.Scheme
var fakeClock *clocktesting.FakeClock
var controller *adoption.Controller

func TestMachineAdoption(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "Machine.Adoption Suite")
}

var _ = BeforeSuite(func() {
	var err error
	logf.SetLogger(textlogger.NewLogger(textlogger.NewConfig()))

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "..", "..", "vendor", "sigs.k8s.io", "cluster-api", "api", "core", "v1beta2"),
			filepath.Join("..", "..", "..", "apis", "crds"),
		},
		ErrorIfCRDPathMissing: true,
	}

	ctx = context.Background()

	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	testScheme = scheme.Scheme
	Expect(capiv1beta2.AddToScheme(testScheme)).To(Succeed())
	Expect(v1alpha1.AddToScheme(testScheme)).To(Succeed())

	cl, err = client.New(cfg, client.Options{Scheme: testScheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(cl).NotTo(BeNil())

	namespace := &corev1.Namespace{}
	namespace.SetName(testNamespace)
	Expect(cl.Create(context.Background(), namespace)).To(Succeed())

	fakeClock = clocktesting.NewFakeClock(time.Now())
	controller = adoption.NewController(fakeClock, cl,
		machine.NewDefaultProvider(ctx, cl),
		machinedeployment.NewDefaultProvider(ctx, cl),
		nil) // the tests call Reconcile directly, so no watch needs the cache
})

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	err := testEnv.Stop()
	Expect(err).NotTo(HaveOccurred())
})
