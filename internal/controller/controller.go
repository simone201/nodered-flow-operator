package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	api "github.com/simone201/nodered-flow-operator/api/v1alpha1"
	"github.com/simone201/nodered-flow-operator/internal/nodered"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	configMapIndex   = ".spec.configMapRef.name"
	destinationIndex = ".spec.destinationRef.name"
	syncInterval     = 60 * time.Second
	retryInterval    = 15 * time.Second
)

var (
	flowFinalizer        = api.GroupVersion.Group + "/remote-tab"
	destinationFinalizer = api.GroupVersion.Group + "/bound-flows"
)

type flowReconciler struct {
	client.Client
	reader client.Reader
	tokens nodered.Tokens
}

type destinationReconciler struct {
	client.Client
	reader client.Reader
	tokens *nodered.Tokens
}

func Setup(ctx context.Context, manager ctrl.Manager) error {
	flows := &flowReconciler{Client: manager.GetClient(), reader: manager.GetAPIReader()}
	indexer := manager.GetFieldIndexer()
	if err := indexer.IndexField(ctx, &api.NodeRedFlow{}, configMapIndex, func(obj client.Object) []string {
		return []string{obj.(*api.NodeRedFlow).Spec.ConfigMapRef.Name}
	}); err != nil {
		return err
	}
	if err := indexer.IndexField(ctx, &api.NodeRedFlow{}, destinationIndex, func(obj client.Object) []string {
		return []string{obj.(*api.NodeRedFlow).Spec.DestinationRef.Name}
	}); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(manager).For(&api.NodeRedFlow{}).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(flows.referencing(configMapIndex))).
		Watches(&api.NodeRedDestination{}, handler.EnqueueRequestsFromMapFunc(flows.referencing(destinationIndex))).
		Complete(flows); err != nil {
		return err
	}
	destinations := &destinationReconciler{Client: flows.Client, reader: flows.reader, tokens: &flows.tokens}
	return ctrl.NewControllerManagedBy(manager).For(&api.NodeRedDestination{}).Complete(destinations)
}

func (r *flowReconciler) referencing(field string) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		var flows api.NodeRedFlowList
		if err := r.List(ctx, &flows, client.InNamespace(obj.GetNamespace()), client.MatchingFields{field: obj.GetName()}); err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "mapping flow references")
			return nil
		}
		requests := make([]reconcile.Request, 0, len(flows.Items))
		for i := range flows.Items {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&flows.Items[i])})
		}
		return requests
	}
}

func (r *flowReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var flow api.NodeRedFlow
	if err := r.reader.Get(ctx, req.NamespacedName, &flow); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	deleting := !flow.DeletionTimestamp.IsZero()
	if deleting && (flow.Spec.RetentionPolicy != api.RetentionDelete || flow.Status.DestinationUID == "" ||
		!controllerutil.ContainsFinalizer(&flow, flowFinalizer)) {
		return ctrl.Result{}, setFinalizer(ctx, r.Client, &flow, flowFinalizer, false)
	}

	var dest api.NodeRedDestination
	key := client.ObjectKey{Namespace: flow.Namespace, Name: flow.Spec.DestinationRef.Name}
	if err := r.reader.Get(ctx, key, &dest); err != nil {
		if apierrors.IsNotFound(err) {
			return r.report(ctx, &flow, "DestinationUnavailable", errors.New("referenced destination does not exist"))
		}
		return ctrl.Result{}, err
	}
	if flow.Status.DestinationUID != "" && flow.Status.DestinationUID != string(dest.UID) {
		return r.report(ctx, &flow, "DestinationChanged", errors.New("referenced destination has a different UID"))
	}
	if !deleting && (!dest.DeletionTimestamp.IsZero() || !controllerutil.ContainsFinalizer(&dest, destinationFinalizer)) {
		return r.report(ctx, &flow, "DestinationUnavailable", errors.New("waiting for an active destination"))
	}

	tab := nodered.ManagedTab(string(flow.UID), flow.Spec.AdoptTabID)
	var desired []nodered.Node
	if !deleting {
		data, err := r.configMapValue(ctx, flow.Namespace, flow.Spec.ConfigMapRef, "flow.json")
		if err != nil {
			return r.report(ctx, &flow, "SourceUnavailable", err)
		}
		desired, err = tab.Parse(data, nodered.Metadata{
			DefaultLabel: flow.Name,
			Label:        flow.Spec.Label,
			Description:  flow.Spec.Description,
			Disabled:     flow.Spec.Disabled,
		})
		if err != nil {
			return r.report(ctx, &flow, "InvalidExport", err)
		}
	}
	nodeRED, err := r.remote(ctx, &dest)
	if err != nil {
		return r.report(ctx, &flow, "DestinationUnavailable", err)
	}
	defer nodeRED.Close()

	// Each retry merges against a fresh revision to preserve a concurrent deploy.
	for range 3 {
		current, err := nodeRED.Read(ctx)
		if err != nil {
			return r.report(ctx, &flow, "RemoteReadFailed", err)
		}
		merged, err := tab.Merge(current.Nodes, desired, flow.Status.TabID != "")
		if err != nil {
			return r.report(ctx, &flow, "OwnershipConflict", err)
		}
		if !deleting && flow.Status.DestinationUID == "" {
			// Finalize retained flows too so a policy change immediately before deletion is honored.
			if err := setFinalizer(ctx, r.Client, &flow, flowFinalizer, true); err != nil {
				return ctrl.Result{}, err
			}
			before := flow.DeepCopy()
			flow.Status.DestinationUID = string(dest.UID)
			if err := r.Status().Patch(ctx, &flow, optimisticPatch(before)); err != nil {
				return ctrl.Result{}, err
			}
			// Start a fresh reconcile so a concurrently terminating destination can't receive a first write.
			return ctrl.Result{RequeueAfter: time.Millisecond}, nil
		}
		if merged != nil {
			if err := nodeRED.Deploy(ctx, current.Revision, merged); errors.Is(err, nodered.ErrConflict) {
				continue
			} else if err != nil {
				return r.report(ctx, &flow, "RemoteDeployFailed", err)
			}
		}
		if deleting {
			return ctrl.Result{}, setFinalizer(ctx, r.Client, &flow, flowFinalizer, false)
		}
		before := flow.DeepCopy()
		flow.Status.TabID = tab.ID
		setCondition(&flow, metav1.ConditionTrue, "Applied", "Node-RED configuration matches the desired tab")
		return ctrl.Result{RequeueAfter: syncInterval}, r.patchStatus(ctx, before, &flow)
	}
	return r.report(ctx, &flow, "RevisionConflict", nodered.ErrConflict)
}

func (r *flowReconciler) report(ctx context.Context, flow *api.NodeRedFlow, reason string, err error) (ctrl.Result, error) {
	before := flow.DeepCopy()
	setCondition(flow, metav1.ConditionFalse, reason, err.Error())
	return ctrl.Result{RequeueAfter: retryInterval}, r.patchStatus(ctx, before, flow)
}

func setCondition(flow *api.NodeRedFlow, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&flow.Status.Conditions, metav1.Condition{
		Type:               "Synced",
		Status:             status,
		ObservedGeneration: flow.Generation,
		Reason:             reason,
		Message:            message,
	})
}

func (r *flowReconciler) patchStatus(ctx context.Context, before, flow *api.NodeRedFlow) error {
	if reflect.DeepEqual(before.Status, flow.Status) {
		return nil
	}
	return r.Status().Patch(ctx, flow, optimisticPatch(before))
}

func (r *flowReconciler) configMapValue(ctx context.Context, namespace string, ref api.ConfigMapReference, defaultKey string) ([]byte, error) {
	key := ref.Key
	if key == "" {
		key = defaultKey
	}
	var cm corev1.ConfigMap
	if err := r.reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ref.Name}, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("ConfigMap %q does not exist", ref.Name)
		}
		return nil, fmt.Errorf("could not read ConfigMap %q", ref.Name)
	}
	if value, ok := cm.Data[key]; ok {
		return []byte(value), nil
	}
	if value, ok := cm.BinaryData[key]; ok {
		return value, nil
	}
	return nil, fmt.Errorf("key %q is missing from ConfigMap %q", key, ref.Name)
}

func (r *flowReconciler) remote(ctx context.Context, dest *api.NodeRedDestination) (*nodered.Client, error) {
	var ca []byte
	if ref := dest.Spec.CAConfigMapRef; ref != nil {
		var err error
		ca, err = r.configMapValue(ctx, dest.Namespace, *ref, "ca.crt")
		if err != nil {
			return nil, err
		}
		if len(ca) == 0 {
			return nil, errors.New("custom CA is empty")
		}
	}
	var credentials nodered.Credentials
	if auth := dest.Spec.Auth; auth != nil {
		var secret corev1.Secret
		if err := r.reader.Get(ctx, client.ObjectKey{Namespace: dest.Namespace, Name: auth.SecretRef.Name}, &secret); err != nil {
			return nil, errors.New("could not read the referenced authentication Secret")
		}
		credentials.Version = string(secret.UID) + "/" + secret.ResourceVersion
		switch auth.Type {
		case "Bearer":
			credentials.Bearer = string(secret.Data["token"])
			if credentials.Bearer == "" {
				return nil, errors.New("authentication Secret requires a non-empty token key")
			}
		case "Password":
			credentials.Username = string(secret.Data["username"])
			credentials.Password = string(secret.Data["password"])
			if credentials.Username == "" || credentials.Password == "" {
				return nil, errors.New("authentication Secret requires non-empty username and password keys")
			}
		default:
			return nil, errors.New("unsupported destination authentication type")
		}
	}
	return nodered.NewClient(dest.Spec.AdminURL, ca, credentials, string(dest.UID), &r.tokens)
}

func (r *destinationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var dest api.NodeRedDestination
	if err := r.reader.Get(ctx, req.NamespacedName, &dest); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if dest.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, setFinalizer(ctx, r.Client, &dest, destinationFinalizer, true)
	}
	if !controllerutil.ContainsFinalizer(&dest, destinationFinalizer) {
		return ctrl.Result{}, nil
	}
	var flows api.NodeRedFlowList
	if err := r.reader.List(ctx, &flows, client.InNamespace(dest.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	for i := range flows.Items {
		flow := &flows.Items[i]
		if flow.Spec.DestinationRef.Name == dest.Name && controllerutil.ContainsFinalizer(flow, flowFinalizer) {
			return ctrl.Result{RequeueAfter: retryInterval}, nil
		}
	}
	r.tokens.Forget(string(dest.UID))
	return ctrl.Result{}, setFinalizer(ctx, r.Client, &dest, destinationFinalizer, false)
}

func setFinalizer(ctx context.Context, c client.Client, obj client.Object, name string, present bool) error {
	before := obj.DeepCopyObject().(client.Object)
	var changed bool
	if present {
		changed = controllerutil.AddFinalizer(obj, name)
	} else {
		changed = controllerutil.RemoveFinalizer(obj, name)
	}
	if !changed {
		return nil
	}
	return c.Patch(ctx, obj, optimisticPatch(before))
}

func optimisticPatch(before client.Object) client.Patch {
	return client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})
}
