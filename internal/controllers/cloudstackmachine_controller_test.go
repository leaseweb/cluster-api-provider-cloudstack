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

package controllers

import (
	"context"
	"fmt"
	"regexp"
	"runtime/debug"
	"testing"
	"time"

	"github.com/apache/cloudstack-go/v2/cloudstack"
	"github.com/go-logr/logr"
	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util"
	v1beta1conditions "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/conditions"
	v1beta1patch "sigs.k8s.io/cluster-api/util/deprecated/v1beta1/patch"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	infrav1 "sigs.k8s.io/cluster-api-provider-cloudstack/api/v1beta3"
	"sigs.k8s.io/cluster-api-provider-cloudstack/pkg/cloud"
	"sigs.k8s.io/cluster-api-provider-cloudstack/pkg/mocks"
	"sigs.k8s.io/cluster-api-provider-cloudstack/pkg/scope"
	dummies "sigs.k8s.io/cluster-api-provider-cloudstack/test/dummies/v1beta3"
)

func TestCloudStackMachineReconcilerIntegrationTests(t *testing.T) {
	var (
		reconciler             CloudStackMachineReconciler
		mockCtrl               *gomock.Controller
		mockClientScopeFactory *scope.MockClientScopeFactory
		mockCSClient           *mocks.MockClient
		mockCSCUser            *mocks.MockClient
		recorder               *events.FakeRecorder
		ctx                    context.Context
	)

	setup := func(t *testing.T) {
		t.Helper()
		mockCtrl = gomock.NewController(t)
		mockClientScopeFactory = scope.NewMockClientScopeFactory(mockCtrl, "")
		mockCSClient = mockClientScopeFactory.MockCSClients().MockCSClient()
		mockCSCUser = mockClientScopeFactory.MockCSClients().MockCSUser()
		recorder = events.NewFakeRecorder(fakeEventBufferSize)
		reconciler = CloudStackMachineReconciler{
			Client:           testEnv.Client,
			Recorder:         recorder,
			ScopeFactory:     mockClientScopeFactory,
			WatchFilterValue: "",
		}
		ctx = t.Context()
		ctx = logr.NewContext(ctx, ctrl.LoggerFrom(ctx))
	}

	teardown := func() {
		mockCtrl.Finish()
	}

	t.Run("Should call CreateVMInstance, go through the expected states and eventually set Status.Ready to true", func(t *testing.T) {
		g := NewWithT(t)

		setup(t)
		defer teardown()

		ns, err := testEnv.CreateNamespace(ctx, fmt.Sprintf("integ-test-%s", util.RandomString(5)))
		g.Expect(err).ToNot(HaveOccurred())
		dummies.SetDummyVars(ns.Name)

		gomock.InOrder(
			mockCSCUser.EXPECT().GetVMInstanceByID(gomock.AssignableToTypeOf(*dummies.CSMachine1.Spec.InstanceID)).
				Return(nil, nil).Times(1),
			mockCSCUser.EXPECT().GetVMInstanceByName(gomock.AssignableToTypeOf(dummies.CSMachine1.Name)).
				Return(nil, nil).Times(1),
			mockCSCUser.EXPECT().CreateVMInstance(
				gomock.AssignableToTypeOf(&infrav1.CloudStackMachine{}),
				gomock.AssignableToTypeOf(&clusterv1.Machine{}),
				gomock.AssignableToTypeOf(&infrav1.CloudStackFailureDomain{}),
				gomock.AssignableToTypeOf(&infrav1.CloudStackAffinityGroup{}),
				gomock.AssignableToTypeOf([]byte{}),
			).Return(&cloudstack.VirtualMachine{
				Id:    *dummies.CSMachine1.Spec.InstanceID,
				Name:  dummies.CSMachine1.Name,
				State: cloud.InstanceStateStopped,
			}, nil).Times(1),
			mockCSCUser.EXPECT().GetVMInstanceByID(gomock.AssignableToTypeOf(*dummies.CSMachine1.Spec.InstanceID)).
				Return(&cloudstack.VirtualMachine{
					Id:    *dummies.CSMachine1.Spec.InstanceID,
					Name:  dummies.CSMachine1.Name,
					State: cloud.InstanceStateStarting,
				}, nil).Times(1),
			mockCSCUser.EXPECT().GetVMInstanceByID(gomock.AssignableToTypeOf(*dummies.CSMachine1.Spec.InstanceID)).
				Return(&cloudstack.VirtualMachine{
					Id:    *dummies.CSMachine1.Spec.InstanceID,
					Name:  dummies.CSMachine1.Name,
					State: cloud.InstanceStateRunning,
				}, nil).Times(1),
		)

		mockCSCUser.EXPECT().GetInstanceAddresses(gomock.Any()).Return([]corev1.NodeAddress{
			{
				Type:    corev1.NodeInternalIP,
				Address: "192.168.1.1",
			},
		}, nil).AnyTimes()

		// Create test objects
		g.Expect(testEnv.Create(ctx, dummies.CAPICluster)).To(Succeed())
		// Set CAPI cluster as owner of the CloudStackCluster.
		dummies.CSCluster.OwnerReferences = append(dummies.CSCluster.OwnerReferences, metav1.OwnerReference{
			Kind:       "Cluster",
			APIVersion: clusterv1.GroupVersion.String(),
			Name:       dummies.CAPICluster.Name,
			UID:        types.UID("cluster-uid"),
		})
		dummies.CSCluster.Spec.FailureDomains = dummies.CSCluster.Spec.FailureDomains[:1]
		dummies.CSCluster.Spec.FailureDomains[0].Name = dummies.CSFailureDomain1.Spec.Name
		g.Expect(testEnv.Create(ctx, dummies.CSCluster)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.ACSEndpointSecret1)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSFailureDomain1)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSISONet1)).To(Succeed())

		// Point CAPI machine Bootstrap secret ref to dummy bootstrap secret.
		dummies.CAPIMachine.Spec.Bootstrap.DataSecretName = &dummies.BootstrapSecret.Name
		g.Expect(testEnv.Create(ctx, dummies.BootstrapSecret)).To(Succeed())

		// Create CAPI and CS machines.
		g.Expect(testEnv.Create(ctx, dummies.CAPIMachine)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSMachine1)).To(Succeed())

		// Fetch the CS Machine that was created.
		key := client.ObjectKey{Namespace: ns.Name, Name: dummies.CSMachine1.Name}
		g.Eventually(func() error {
			return testEnv.Get(ctx, key, dummies.CSMachine1)
		}, timeout).Should(Succeed())

		// Set owner ref from CAPI machine to CS machine and patch back the CS machine.
		g.Eventually(func() error {
			ph, err := v1beta1patch.NewHelper(dummies.CSMachine1, testEnv.Client)
			g.Expect(err).ToNot(HaveOccurred())
			dummies.CSMachine1.OwnerReferences = append(dummies.CSMachine1.OwnerReferences, metav1.OwnerReference{
				Kind:       "Machine",
				APIVersion: clusterv1.GroupVersion.String(),
				Name:       dummies.CAPIMachine.Name,
				UID:        "uniqueness",
			})
			if dummies.CSMachine1.Labels == nil {
				dummies.CSMachine1.Labels = map[string]string{}
			}
			dummies.CSMachine1.Labels[infrav1.FailureDomainLabelName] =
				infrav1.FailureDomainHashedMetaName(dummies.CSMachine1.Spec.FailureDomainName, dummies.CAPICluster.Name)

			return ph.Patch(ctx, dummies.CSMachine1, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())
		// Mark both Cluster and CloudStackCluster ready (v1beta2 readiness semantics).
		markClustersReady(ctx, g, testEnv.Client, dummies.CAPICluster, dummies.CSCluster)
		// Explicitly wait until the CloudStackCluster status.Ready is observable before first reconcile.
		g.Eventually(func() bool {
			ref := &infrav1.CloudStackCluster{}
			if err := testEnv.Get(ctx, client.ObjectKey{Namespace: dummies.CSCluster.Namespace, Name: dummies.CSCluster.Name}, ref); err != nil {
				return false
			}
			return ref.Status.Ready
		}, timeout).Should(BeTrue())

		defer func() {
			if err := recover(); err != nil {
				g.Fail(FailMessage(err))
			}
			g.Expect(testEnv.Cleanup(dummies.CAPICluster, dummies.CSCluster, dummies.ACSEndpointSecret1, dummies.CSFailureDomain1, dummies.CSISONet1, dummies.BootstrapSecret, dummies.CAPIMachine, dummies.CSMachine1, ns)).To(Succeed())
		}()

		// Check that the machine was created correctly before reconciling.
		machineKey := client.ObjectKey{Namespace: ns.Name, Name: dummies.CSMachine1.Name}
		machine := &infrav1.CloudStackMachine{}
		g.Eventually(func() bool {
			err := testEnv.Get(ctx, machineKey, machine)
			return err == nil
		}, timeout).Should(BeTrue())

		result, err := reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: ns.Name,
				Name:      dummies.CSMachine1.Name,
			},
		})
		g.Expect(err).ToNot(HaveOccurred())
		// The CloudStackMachine should be requeued because it is not operational (it is stopped).
		g.Expect(result.RequeueAfter).ToNot(BeZero())

		// Reconcile again (it is starting).
		result, err = reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: ns.Name,
				Name:      dummies.CSMachine1.Name,
			},
		})
		g.Expect(err).ToNot(HaveOccurred())
		// The CloudStackMachine should be requeued because it is not operational (it is starting).
		g.Expect(result.RequeueAfter).ToNot(BeZero())

		// Set node ref on CAPI machine to simulate that the machine is operational.
		g.Eventually(func() error {
			ph, err := v1beta1patch.NewHelper(dummies.CAPIMachine, testEnv.Client)
			g.Expect(err).ToNot(HaveOccurred())
			dummies.CAPIMachine.Status.NodeRef = clusterv1.MachineNodeReference{
				Name: "test-node",
			}

			return ph.Patch(ctx, dummies.CAPIMachine, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())

		// Reconcile again (it is running).
		result, err = reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: ns.Name,
				Name:      dummies.CSMachine1.Name,
			},
		})
		g.Expect(err).ToNot(HaveOccurred())
		// The CloudStackMachine should not be requeued because it is operational at this point.
		g.Expect(result.RequeueAfter).To(BeZero())

		// Eventually the machine should set ready to true.
		g.Eventually(func() bool {
			tempMachine := &infrav1.CloudStackMachine{}
			key := client.ObjectKey{Namespace: ns.Name, Name: dummies.CSMachine1.Name}
			if err := testEnv.Get(ctx, key, tempMachine); err == nil {
				if tempMachine.Status.Ready {
					return len(tempMachine.ObjectMeta.Finalizers) > 0
				}
			}

			return false
		}, timeout).Should(BeTrue())
	})

	t.Run("Should call DestroyVMInstance when CS machine deleted", func(t *testing.T) {
		g := NewWithT(t)

		setup(t)
		defer teardown()

		ns, err := testEnv.CreateNamespace(ctx, fmt.Sprintf("integ-test-%s", util.RandomString(5)))
		g.Expect(err).ToNot(HaveOccurred())
		dummies.SetDummyVars(ns.Name)

		gomock.InOrder(
			mockCSCUser.EXPECT().GetVMInstanceByID(gomock.AssignableToTypeOf(*dummies.CSMachine1.Spec.InstanceID)).
				Return(&cloudstack.VirtualMachine{
					Id:    *dummies.CSMachine1.Spec.InstanceID,
					Name:  dummies.CSMachine1.Name,
					State: cloud.InstanceStateRunning,
				}, nil).Times(2),
			mockCSCUser.EXPECT().GetVMInstanceByID(gomock.AssignableToTypeOf(*dummies.CSMachine1.Spec.InstanceID)).
				Return(&cloudstack.VirtualMachine{
					Id:    *dummies.CSMachine1.Spec.InstanceID,
					Name:  dummies.CSMachine1.Name,
					State: cloud.InstanceStateDestroyed,
				}, nil).Times(1),
		)
		mockCSCUser.EXPECT().GetInstanceAddresses(gomock.AssignableToTypeOf(&cloudstack.VirtualMachine{
			Id:    *dummies.CSMachine1.Spec.InstanceID,
			Name:  dummies.CSMachine1.Name,
			State: cloud.InstanceStateRunning,
		})).Return([]corev1.NodeAddress{
			{
				Type:    corev1.NodeInternalIP,
				Address: "192.168.1.1",
			},
		}, nil).Times(1)
		mockCSClient.EXPECT().DestroyVMInstance(gomock.AssignableToTypeOf(&infrav1.CloudStackMachine{
			ObjectMeta: metav1.ObjectMeta{
				Name:      dummies.CSMachine1.Name,
				Namespace: ns.Name,
			},
			Spec: infrav1.CloudStackMachineSpec{
				InstanceID: dummies.CSMachine1.Spec.InstanceID,
			},
		})).Return(fmt.Errorf("VM deletion in progress")).Times(1)

		// Create test objects
		g.Expect(testEnv.Create(ctx, dummies.CAPICluster)).To(Succeed())
		// Set CAPI cluster as owner of the CloudStackCluster.
		dummies.CSCluster.OwnerReferences = append(dummies.CSCluster.OwnerReferences, metav1.OwnerReference{
			Kind:       "Cluster",
			APIVersion: clusterv1.GroupVersion.String(),
			Name:       dummies.CAPICluster.Name,
			UID:        types.UID("cluster-uid"),
		})
		dummies.CSCluster.Spec.FailureDomains = dummies.CSCluster.Spec.FailureDomains[:1]
		dummies.CSCluster.Spec.FailureDomains[0].Name = dummies.CSFailureDomain1.Spec.Name
		g.Expect(testEnv.Create(ctx, dummies.CSCluster)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.ACSEndpointSecret1)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSFailureDomain1)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSISONet1)).To(Succeed())

		// Point CAPI machine Bootstrap secret ref to dummy bootstrap secret.
		dummies.CAPIMachine.Spec.Bootstrap.DataSecretName = &dummies.BootstrapSecret.Name
		g.Expect(testEnv.Create(ctx, dummies.BootstrapSecret)).To(Succeed())

		// Create CAPI & set NodeRef (simulate operational).
		g.Expect(testEnv.Create(ctx, dummies.CAPIMachine)).To(Succeed())
		g.Eventually(func() error {
			ph, err2 := v1beta1patch.NewHelper(dummies.CAPIMachine, testEnv.Client)
			g.Expect(err2).ToNot(HaveOccurred())
			dummies.CAPIMachine.Status.NodeRef = clusterv1.MachineNodeReference{Name: "test-node"}
			return ph.Patch(ctx, dummies.CAPIMachine, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())

		// Create CS machine.
		g.Expect(testEnv.Create(ctx, dummies.CSMachine1)).To(Succeed())

		// Fetch & patch owner ref + labels/finalizer/state.
		key := client.ObjectKey{Namespace: ns.Name, Name: dummies.CSMachine1.Name}
		g.Eventually(func() error { return testEnv.Get(ctx, key, dummies.CSMachine1) }, timeout).Should(Succeed())
		g.Eventually(func() error {
			ph, err2 := v1beta1patch.NewHelper(dummies.CSMachine1, testEnv.Client)
			g.Expect(err2).ToNot(HaveOccurred())
			dummies.CSMachine1.OwnerReferences = append(dummies.CSMachine1.OwnerReferences, metav1.OwnerReference{
				Kind:       "Machine",
				APIVersion: clusterv1.GroupVersion.String(),
				Name:       dummies.CAPIMachine.Name,
				UID:        "uniqueness",
			})
			controllerutil.AddFinalizer(dummies.CSMachine1, infrav1.MachineFinalizer)
			dummies.CSMachine1.Status.InstanceState = cloud.InstanceStateRunning
			// Keep original logical FailureDomainName ("fd1"); only ensure label is present.
			if dummies.CSMachine1.Labels == nil {
				dummies.CSMachine1.Labels = map[string]string{}
			}
			dummies.CSMachine1.Labels[infrav1.FailureDomainLabelName] =
				infrav1.FailureDomainHashedMetaName(dummies.CSMachine1.Spec.FailureDomainName, dummies.CAPICluster.Name)
			return ph.Patch(ctx, dummies.CSMachine1, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())

		// Mark clusters ready per new v1beta2 readiness semantics.
		markClustersReady(ctx, g, testEnv.Client, dummies.CAPICluster, dummies.CSCluster)
		// Ensure readiness is visible to reconciler cache before invoking reconcile.
		g.Eventually(func() bool {
			ref := &infrav1.CloudStackCluster{}
			if err := testEnv.Get(ctx, client.ObjectKey{Namespace: dummies.CSCluster.Namespace, Name: dummies.CSCluster.Name}, ref); err != nil {
				return false
			}
			return ref.Status.Ready
		}, timeout).Should(BeTrue())

		defer func() {
			if err := recover(); err != nil {
				g.Fail(FailMessage(err))
			}
			g.Expect(testEnv.Cleanup(dummies.CAPICluster, dummies.CSCluster, dummies.ACSEndpointSecret1, dummies.CSFailureDomain1, dummies.CSISONet1,
				dummies.BootstrapSecret, dummies.CAPIMachine, dummies.CSMachine1, ns)).To(Succeed())
		}()

		// Initial reconcile (normal, should set Ready).
		result, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{
			Namespace: ns.Name, Name: dummies.CSMachine1.Name}})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.RequeueAfter).To(BeZero())

		// Confirm machine becomes Ready.
		g.Eventually(func() bool {
			m := &infrav1.CloudStackMachine{}
			if testEnv.Get(ctx, key, m) == nil {
				return m.Status.Ready
			}
			return false
		}, timeout).Should(BeTrue())

		// Delete CS machine (sets deletion timestamp).
		g.Expect(testEnv.Delete(ctx, dummies.CSMachine1)).To(Succeed())
		g.Eventually(func() bool {
			m := &infrav1.CloudStackMachine{}
			if testEnv.Get(ctx, key, m) == nil {
				return m.DeletionTimestamp != nil
			}
			return false
		}, timeout).Should(BeTrue())

		// First delete reconcile (Destroy invoked, expect requeue).
		result, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{
			Namespace: ns.Name, Name: dummies.CSMachine1.Name}})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.RequeueAfter).To(Equal(10 * time.Second))

		// Second delete reconcile (VM now destroyed -> finalizer removed -> no requeue).
		result, err = reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{
			Namespace: ns.Name, Name: dummies.CSMachine1.Name}})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.RequeueAfter).To(BeZero())

		// Eventually object disappears.
		g.Eventually(func() bool {
			m := &infrav1.CloudStackMachine{}
			if err := testEnv.Get(ctx, key, m); err != nil {
				return errors.IsNotFound(err)
			}

			return false
		}, timeout).Should(BeTrue())
	})

	t.Run("Should wait without a panic while the Cluster has not reported its infrastructure as provisioned", func(t *testing.T) {
		g := NewWithT(t)

		setup(t)
		defer teardown()

		ns, err := testEnv.CreateNamespace(ctx, fmt.Sprintf("integ-test-%s", util.RandomString(5)))
		g.Expect(err).ToNot(HaveOccurred())
		dummies.SetDummyVars(ns.Name)

		// Create test objects
		g.Expect(testEnv.Create(ctx, dummies.CAPICluster)).To(Succeed())
		// Set CAPI cluster as owner of the CloudStackCluster.
		dummies.CSCluster.OwnerReferences = append(dummies.CSCluster.OwnerReferences, metav1.OwnerReference{
			Kind:       "Cluster",
			APIVersion: clusterv1.GroupVersion.String(),
			Name:       dummies.CAPICluster.Name,
			UID:        types.UID("cluster-uid"),
		})
		dummies.CSCluster.Spec.FailureDomains = dummies.CSCluster.Spec.FailureDomains[:1]
		dummies.CSCluster.Spec.FailureDomains[0].Name = dummies.CSFailureDomain1.Spec.Name
		g.Expect(testEnv.Create(ctx, dummies.CSCluster)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.ACSEndpointSecret1)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSFailureDomain1)).To(Succeed())

		// Point CAPI machine Bootstrap secret ref to dummy bootstrap secret.
		dummies.CAPIMachine.Spec.Bootstrap.DataSecretName = &dummies.BootstrapSecret.Name
		g.Expect(testEnv.Create(ctx, dummies.BootstrapSecret)).To(Succeed())

		// Create CAPI and CS machines.
		g.Expect(testEnv.Create(ctx, dummies.CAPIMachine)).To(Succeed())
		g.Expect(testEnv.Create(ctx, dummies.CSMachine1)).To(Succeed())

		// Fetch the CS Machine that was created.
		key := client.ObjectKey{Namespace: ns.Name, Name: dummies.CSMachine1.Name}
		g.Eventually(func() error {
			return testEnv.Get(ctx, key, dummies.CSMachine1)
		}, timeout).Should(Succeed())

		// Set owner ref from CAPI machine to CS machine and patch back the CS machine.
		g.Eventually(func() error {
			ph, err := v1beta1patch.NewHelper(dummies.CSMachine1, testEnv.Client)
			g.Expect(err).ToNot(HaveOccurred())
			dummies.CSMachine1.OwnerReferences = append(dummies.CSMachine1.OwnerReferences, metav1.OwnerReference{
				Kind:       "Machine",
				APIVersion: clusterv1.GroupVersion.String(),
				Name:       dummies.CAPIMachine.Name,
				UID:        "uniqueness",
			})
			if dummies.CSMachine1.Labels == nil {
				dummies.CSMachine1.Labels = map[string]string{}
			}
			dummies.CSMachine1.Labels[infrav1.FailureDomainLabelName] =
				infrav1.FailureDomainHashedMetaName(dummies.CSMachine1.Spec.FailureDomainName, dummies.CAPICluster.Name)

			return ph.Patch(ctx, dummies.CSMachine1, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())

		// Mark only the CloudStackCluster ready. This is the state between the CloudStackCluster becoming
		// ready and the Cluster controller setting status.initialization.infrastructureProvisioned.
		g.Eventually(func() error {
			ph, err := v1beta1patch.NewHelper(dummies.CSCluster, testEnv.Client)
			if err != nil {
				return err
			}
			dummies.CSCluster.Status.Ready = true

			return ph.Patch(ctx, dummies.CSCluster, v1beta1patch.WithStatusObservedGeneration{})
		}, timeout).Should(Succeed())
		g.Eventually(func() bool {
			ref := &infrav1.CloudStackCluster{}
			if err := testEnv.Get(ctx, client.ObjectKey{Namespace: dummies.CSCluster.Namespace, Name: dummies.CSCluster.Name}, ref); err != nil {
				return false
			}

			return ref.Status.Ready
		}, timeout).Should(BeTrue())

		defer func() {
			if err := recover(); err != nil {
				g.Fail(FailMessage(err))
			}
			g.Expect(testEnv.Cleanup(dummies.CAPICluster, dummies.CSCluster, dummies.ACSEndpointSecret1, dummies.CSFailureDomain1, dummies.BootstrapSecret, dummies.CAPIMachine, dummies.CSMachine1, ns)).To(Succeed())
		}()

		result, err := reconciler.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{
				Namespace: ns.Name,
				Name:      dummies.CSMachine1.Name,
			},
		})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(result.RequeueAfter).To(BeZero())

		// The machine reports that it is waiting for the cluster infrastructure.
		g.Eventually(func() string {
			machine := &infrav1.CloudStackMachine{}
			if err := testEnv.Get(ctx, key, machine); err != nil {
				return ""
			}
			condition := v1beta1conditions.Get(machine, infrav1.InstanceReadyCondition)
			if condition == nil {
				return ""
			}

			return condition.Reason
		}, timeout).Should(Equal(infrav1.WaitingForClusterInfrastructureReason))
	})
}

// FailMessage returns message for gomega matcher if panic happened.
func FailMessage(err interface{}) string {
	message := ShortPanicMessage()
	if message == "" {
		return "Expected panic to be nil"
	}

	return fmt.Sprintf(
		"Expected:\n\t\t%s\n\t%s\nto be nil",
		err, message,
	)
}

// ShortPanicMessage returns the exact line where the panic occurred.
func ShortPanicMessage() string {
	group := "trace"
	re := regexp.MustCompile(`panic.go.+\n.+\n(?P<` + group + `>.+)`)

	matches := re.FindStringSubmatch(string(debug.Stack()))
	if len(matches) == 0 {
		return ""
	}

	return matches[re.SubexpIndex(group)]
}
