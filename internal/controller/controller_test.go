package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	api "github.com/simone201/nodered-flow-operator/api/v1alpha1"
	"github.com/simone201/nodered-flow-operator/internal/nodered"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestFlowLifecycleWithConcurrentDeployAndOutage(t *testing.T) {
	const exported = `[{"id":"export","type":"tab","label":"Original"}]`
	var mu sync.Mutex
	remote := json.RawMessage(`[{"id":"existing","type":"tab"}]`)
	revision := "first"
	deploys := 0
	outage := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/flows" || r.Header.Get("Node-RED-API-Version") != "v2" {
			t.Error("unexpected API request")
		}
		if outage {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"rev": revision, "flows": remote})
			return
		}
		if r.Header.Get("Node-RED-Deployment-Type") != "flows" {
			t.Error("wrong deployment mode")
		}
		var request struct {
			Rev   string
			Flows json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Rev != revision {
			t.Errorf("deploy used the wrong revision or body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		deploys++
		if deploys == 1 {
			// A user added an unrelated tab since the last read.
			revision += "-editor"
			remote = json.RawMessage(`[{"id":"existing","type":"tab"},{"id":"concurrent","type":"tab"}]`)
			w.WriteHeader(http.StatusConflict)
			return
		}
		remote = request.Flows
		revision += "-operator"
		if deploys == 2 {
			// The deploy committed but the client never received confirmation.
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer server.Close()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	dest := &api.NodeRedDestination{
		ObjectMeta: metav1.ObjectMeta{Name: "runtime", Namespace: "test", UID: "destination-uid"},
		Spec:       api.NodeRedDestinationSpec{AdminURL: server.URL},
	}
	source := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "source", Namespace: "test"},
		Data:       map[string]string{"flow.json": exported},
	}
	flow := &api.NodeRedFlow{
		ObjectMeta: metav1.ObjectMeta{Name: "flow", Namespace: "test", UID: "flow-uid"},
		Spec: api.NodeRedFlowSpec{
			DestinationRef: api.LocalReference{Name: dest.Name},
			ConfigMapRef:   api.ConfigMapReference{LocalReference: api.LocalReference{Name: source.Name}},
		},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(flow).WithObjects(flow, dest, source).Build()
	flows := &flowReconciler{Client: kube, reader: kube}
	destinations := &destinationReconciler{Client: kube, reader: kube, tokens: &flows.tokens}
	flowKey := client.ObjectKeyFromObject(flow)
	destKey := client.ObjectKeyFromObject(dest)
	reconcileFlow := func() {
		t.Helper()
		if _, err := flows.Reconcile(t.Context(), ctrl.Request{NamespacedName: flowKey}); err != nil {
			t.Fatal(err)
		}
	}
	reconcileDestination := func() {
		t.Helper()
		if _, err := destinations.Reconcile(t.Context(), ctrl.Request{NamespacedName: destKey}); err != nil {
			t.Fatal(err)
		}
	}
	reconcileDestination()
	reconcileFlow()
	reconcileFlow()
	reconcileFlow()
	reconcileFlow()
	if err := kube.Get(t.Context(), flowKey, flow); err != nil {
		t.Fatal(err)
	}
	if !controllerutil.ContainsFinalizer(flow, flowFinalizer) || !meta.IsStatusConditionTrue(flow.Status.Conditions, "Synced") {
		t.Fatalf("flow did not recover and become synced: %+v", flow.Status)
	}
	checkRemote := func(count int, label string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		var objects []nodered.Node
		if err := json.Unmarshal(remote, &objects); err != nil {
			t.Fatal(err)
		}
		if deploys != count || len(objects) < 2 || string(objects[0]["id"]) != `"existing"` || string(objects[1]["id"]) != `"concurrent"` {
			t.Fatalf("deploys = %d, remote = %s", deploys, remote)
		}
		if label == "" && len(objects) != 2 || label != "" && (len(objects) != 3 || string(objects[2]["label"]) != label) {
			t.Fatalf("unexpected managed tab: %s", remote)
		}
	}
	checkRemote(2, `"Original"`)
	if err := kube.Get(t.Context(), client.ObjectKeyFromObject(source), source); err != nil {
		t.Fatal(err)
	}
	source.Data["flow.json"] = `[{"id":"export","type":"tab","label":"Updated"}]`
	if err := kube.Update(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	reconcileFlow()
	checkRemote(3, `"Updated"`)

	mu.Lock()
	remote = json.RawMessage(`[{"id":"existing","type":"tab"},{"id":"concurrent","type":"tab"}]`)
	revision += "-drift"
	mu.Unlock()
	reconcileFlow()
	checkRemote(4, `"Updated"`)

	if err := kube.Delete(t.Context(), dest); err != nil {
		t.Fatal(err)
	}
	reconcileDestination()
	if err := kube.Get(t.Context(), destKey, dest); err != nil || dest.DeletionTimestamp.IsZero() {
		t.Fatalf("expected destination cleanup to wait for the flow: %v", err)
	}
	if err := kube.Delete(t.Context(), source); err != nil {
		t.Fatal(err)
	}
	flow.Spec.RetentionPolicy = api.RetentionDelete
	if err := kube.Update(t.Context(), flow); err != nil {
		t.Fatal(err)
	}
	if err := kube.Delete(t.Context(), flow); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	outage = true
	mu.Unlock()
	reconcileFlow()
	if err := kube.Get(t.Context(), flowKey, flow); err != nil || !controllerutil.ContainsFinalizer(flow, flowFinalizer) {
		t.Fatalf("outage removed flow finalizer: %v", err)
	}
	mu.Lock()
	outage = false
	mu.Unlock()
	reconcileFlow()
	reconcileDestination()
	if err := kube.Get(t.Context(), flowKey, flow); !apierrors.IsNotFound(err) {
		t.Fatalf("flow remains after successful cleanup: %v", err)
	}
	if err := kube.Get(t.Context(), destKey, dest); !apierrors.IsNotFound(err) {
		t.Fatalf("destination remains after successful cleanup: %v", err)
	}
	checkRemote(5, "")
}

func TestRetainDeletionDoesNotRequireDestination(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []api.RetentionPolicy{"", api.RetentionRetain} {
		name := "omitted"
		if policy != "" {
			name = string(policy)
		}
		t.Run(name, func(t *testing.T) {
			now := metav1.Now()
			flow := &api.NodeRedFlow{
				ObjectMeta: metav1.ObjectMeta{
					Name: "flow", Namespace: "test", UID: "flow-uid",
					DeletionTimestamp: &now, Finalizers: []string{flowFinalizer},
				},
				Spec: api.NodeRedFlowSpec{
					DestinationRef:  api.LocalReference{Name: "unavailable"},
					RetentionPolicy: policy,
				},
				Status: api.NodeRedFlowStatus{DestinationUID: "destination-uid", TabID: "managed"},
			}
			kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(flow).WithObjects(flow).Build()
			r := &flowReconciler{Client: kube, reader: kube}
			key := client.ObjectKeyFromObject(flow)
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			if err := kube.Get(t.Context(), key, flow); !apierrors.IsNotFound(err) {
				t.Fatalf("retention policy %q did not let resource deletion finish: %v", policy, err)
			}
		})
	}
}
