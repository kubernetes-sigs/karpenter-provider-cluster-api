# Getting Started

The process for running the Cluster API Karpenter provider contains several
manual steps which must be performed before it will operate.

## Prerequisites

These instructions work best with the following versions and settings:

| Component | Version |
|-----------|---------|
| karpenter-provider-cluster-api | 0.3.0 |
| cluster-api | 1.13 |
| karpenter | 1.14 |
| kubernetes | 1.35 |

Karpenter is connected to Cluster API management with `--cluster-api-kubeconfig` flag.

```
+-------------------------+                        +---------------------------+
|  mgmt                   |                        |  workload                 |
|  +-------------------+  | cluster-api-kubeconfig | ------------------------  |
|  | MachineDeployment |  |<-----------------------+  Karpenter                |
|  +-------------------+  |                        |  +---------------------+  |
|  +-------------------+  |                        |  | ClusterAPINodeClass |  |
|  |    MachineSet     |  |                        |  +---------------------+  |
|  +-------------------+  |                        |  +---------------------+  |
|  +-------------------+  |                        |  |       NodePool      |  |
|  |      Machine      |  |                        |  +---------------------+  |
|  +-------------------+  |                        |  +---------------------+  |
+-------------------------+                        |  |      NodeClaim      |  |
                                                   |  +---------------------+  |
                                                   +---------------------------+
```

## Building

You will need to build the binary for the Karpenter Cluster API provider. To do
this you will need a few prerequisities:

* make
* Go language 1.26.10+

The next step is to clone this repository and navigate to the directory in
a shell.

This repository does not contain the necessary dependencies for building the controller,
you will need to download them. The most convenient way to do this is by running the
`vendor` target in the makefile. Type the following in your shell:

```shell
make vendor
```

After installing the dependencies, whether in the repo or your Go installation, you
are ready to build the binary by typing the following in your shell:

```shell
make build
```

If there are no errors with the build, you should have a new directory and file in
the repository: `bin/karpenter-clusterapi-controller`.

This is the binary used for running the Karpenter Cluster API provider.

## Running

To run the Karpenter Cluster API provider you will need to configure the environment
in which the binary is running (whether locally or in a Pod).

### Kubernetes credential configuration

The Karpenter binary assumes that it is running in an environment with a kubeconfig
available, such as a Pod with a ServiceAccount. Functionally, this means that the
environment variable `KUBECONFIG` should be set to the configuration file associated
with the cluster that Karpenter will manage, e.g. where the Node, Pods, NodePools,
NodeClasses, and NodeClaims will reside.

Additionally, the Karpenter Cluster API provider needs to have a kubeconfig for the
cluster where the Cluster API resources (Machines, MachineDeployments, etc.) will reside.
Specify the kubeconfig for the Cluster API management cluster by setting the `--cluster-api-kubeconfig`
command line flag.

If you are using a joined cluster, where the Cluster API resources reside in the same
cluster as the Karpenter resources, then you do not need to specify a separate kubeconfig
using the command line flag.

### Namespace configuration

Karpenter wants to know the namespace where it will be running. This can be set with the
environment variable `SYSTEM_NAMESPACE`.

### Other configurations

Please see the [Karpenter documentation on settings](https://karpenter.sh/docs/reference/settings/)
for more configuration options.

### Configuring the Karpenter resources

To engage Karpenter in the cluster you will need to create a NodePool, NodeClaim and a ClusterAPINodeClass at
the minimum. For a deeper discussion of NodePools, NodeClaims and NodeClasses, please see the
[Karpenter documentation on concepts](https://karpenter.sh/docs/concepts/).

To properly configure a cluster for Karpenter, you will need to apply the custom resources for NodePool, NodeClaim,
and ClusterAPINodeClass. If building from source, run the following commands from the root of the repository:
```
kubectl apply -f pkg/apis/crds/karpenter.cluster.x-k8s.io_clusterapinodeclasses.yaml
kubectl apply -f pkg/apis/crds/karpenter.sh_nodeclaims.yaml
kubectl apply -f pkg/apis/crds/karpenter.sh_nodepools.yaml
kubectl apply -f pkg/apis/crds/karpenter.sh_nodeoverlays.yaml
kubectl apply -f pkg/apis/crds/autoscaling.x-k8s.io_capacitybuffers.yaml
```
If you are installing from a release, please refer to the release artifacts for the custom resource manifests.

The following are basic examples of the NodePool and ClusterAPINodeClass resources. In brief,
the NodePool will match on any node that contains the well-known Kubernetes architecture label
with a value of `amd64`. Further, the ClusterAPINodeClass will match any MachineDeployment
which is participating in Karpenter (see Configuring the Cluster API resources).

**Example NodePool**
```yaml
apiVersion: karpenter.sh/v1
kind: NodePool
metadata:
  name: default
spec:
  template:
    spec:
      requirements:
        - key: "kubernetes.io/arch"
          operator: In
          values: ["amd64"]
      nodeClassRef:
        group: karpenter.cluster.x-k8s.io
        kind: ClusterAPINodeClass
        name: default
```

**Example ClusterAPINodeClass**
```yaml
apiVersion: karpenter.cluster.x-k8s.io/v1alpha1
kind: ClusterAPINodeClass
metadata:
  name: default
spec: {}
```

### Upgrading nodes

Both Karpenter and Cluster API can replace a node whose Machine no longer matches its
MachineDeployment, for example after a Kubernetes version bump or a template change.
`spec.upgrades.managedBy` on the ClusterAPINodeClass chooses which one does.

**`ClusterAPI`** (the default) leaves upgrades to Cluster API. Karpenter does not report
drift for MachineDeployment changes, and when a rollout replaces Karpenter's Machines the
provider adopts the replacement Machines, creating a NodeClaim for each, so Karpenter keeps
managing the pool. To also stop Karpenter replacing nodes for its own drift reasons, add a
disruption budget to the NodePool:
```yaml
apiVersion: karpenter.sh/v1
kind: NodePool
spec:
  disruption:
    budgets:
      - nodes: "0"
        reasons: ["Drifted"]
```

**`Karpenter`** makes Karpenter replace nodes. A NodeClaim whose Machine belongs to a
MachineSet other than its MachineDeployment's current one is reported as drifted, and
Karpenter replaces it within the NodePool's disruption budgets. Set the MachineDeployment's
rollout strategy to `OnDelete`, so Cluster API does not replace the same Machines itself:
```yaml
apiVersion: karpenter.cluster.x-k8s.io/v1alpha1
kind: ClusterAPINodeClass
metadata:
  name: default
spec:
  upgrades:
    managedBy: Karpenter
---
apiVersion: cluster.x-k8s.io/v1beta1
kind: MachineDeployment
spec:
  strategy:
    type: OnDelete
```

### Configuring the Cluster API resources

The Karpenter Cluster API provider is designed to inspect Cluster API MachineDeployment
resources to learn about the instance types it can create. There are a few things to
adjust on your MachineDeployment resources to ensure that they will be properly assessed
by Karpenter.

1. Add the label `node.cluster.x-k8s.io/karpenter-member` to any MachineDeployment that should
  be considered by Karpenter.
1. Add the [scale from zero annotations](https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20210310-opt-in-autoscaling-from-zero.md#machineset-and-machinedeployment-annotations) to your MachineDeployments so that Karpenter knows
  the shape of those instances.
1. Add any labels that will be expected to be on created Nodes to your MachineDeployments using
  either the [metadata propagation rules](https://cluster-api.sigs.k8s.io/developer/architecture/controllers/metadata-propagation.html?highlight=metadata%20pro#machinedeployment)
  or the [scale from zero annotations](https://github.com/kubernetes-sigs/cluster-api/blob/main/docs/proposals/20210310-opt-in-autoscaling-from-zero.md#machineset-and-machinedeployment-annotations) for labels.

For example, if a MachineDeployment will have instances with 128G of RAM, 16 CPU cores, and
maximim Pod density of 100 pods, and it will be used with the example NodePool shown earlier it
should have the following annotations:
```yaml
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  annotations:
    capacity.cluster-autoscaler.kubernetes.io/maxPods: "100"
    capacity.cluster-autoscaler.kubernetes.io/memory: "128G"
    capacity.cluster-autoscaler.kubernetes.io/cpu: "16"
    capacity.cluster-autoscaler.kubernetes.io/labels: kubernetes.io/arch=amd64
```

Further, it should have the following label:
```yaml
apiVersion: cluster.x-k8s.io/v1beta2
kind: MachineDeployment
metadata:
  labels:
    node.cluster.x-k8s.io/karpenter-member: ""
```

### Run Karpenter Cluster API provider

Execute the following command to run Karpenter Cluster API Provider in the workload cluster.

```
./bin/karpenter-clusterapi-controller --cluster-api-kubeconfig <mgmt.kubeconfig> --leader-election-namespace kube-system
```

**Caution:**  
Because `--leader-election-namespace` defaults to empty, running `bin/karpenter-clusterapi-controller` without this flag and outside an in-cluster environment will result in an error.

### Demonstration of Karpenter Cluster API provider

This is a demo that was given during the Cluster API office hours meeting on 2024-08-07.

[YouTube video player](https://www.youtube.com/embed/BZz5ibGP7ZQ?si=0Ql-p6hJZHXYfmKB)
