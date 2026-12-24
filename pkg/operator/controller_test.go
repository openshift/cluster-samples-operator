package operator

import (
	"testing"
	"time"

	configv1 "github.com/openshift/api/config/v1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	cache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
)

func TestConfigNamespaceSecretInformerScopesListAndWatch(t *testing.T) {
	client := kubefake.NewSimpleClientset()
	factory := newConfigNamespaceSecretInformerFactory(client)
	factory.Core().V1().Secrets().Informer()

	stopCh := make(chan struct{})
	defer close(stopCh)
	factory.Start(stopCh)

	const expectedSelector = "metadata.name=pull-secret"
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		listSeen, watchSeen := false, false
		for _, action := range client.Actions() {
			if action.GetNamespace() != "openshift-config" || action.GetResource().Resource != "secrets" {
				t.Fatalf("unexpected informer action: %#v", action)
			}
			switch action := action.(type) {
			case kubetesting.ListAction:
				listSeen = true
				if got := action.GetListRestrictions().Fields.String(); got != expectedSelector {
					t.Fatalf("list field selector = %q, want %q", got, expectedSelector)
				}
			case kubetesting.WatchAction:
				watchSeen = true
				if got := action.GetWatchRestrictions().Fields.String(); got != expectedSelector {
					t.Fatalf("watch field selector = %q, want %q", got, expectedSelector)
				}
			default:
				t.Fatalf("unexpected informer action: %#v", action)
			}
		}
		if listSeen && watchSeen {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("informer did not list and watch the pull-secret")
		}
	}
}

func TestImageConfigInformerEventHandler(t *testing.T) {
	controller := &Controller{
		crWorkqueue: workqueue.NewNamedRateLimitingQueue(workqueue.DefaultControllerRateLimiter(), "test"),
	}
	eventHandler := controller.imageConfigInformerEventHandler()

	eventHandler.AddFunc(&configv1.Image{ObjectMeta: metav1.ObjectMeta{Name: "not-cluster"}})
	if controller.crWorkqueue.Len() != 0 {
		t.Fatal("non-cluster image config queued a samples config reconcile")
	}

	eventHandler.AddFunc(&configv1.Image{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}})
	if controller.crWorkqueue.Len() != 1 {
		t.Fatal("cluster image config did not queue a samples config reconcile")
	}

	deleteController := &Controller{
		crWorkqueue: workqueue.NewNamedRateLimitingQueue(workqueue.DefaultControllerRateLimiter(), "test-delete"),
	}
	deleteEventHandler := deleteController.imageConfigInformerEventHandler()
	deleteEventHandler.DeleteFunc(cache.DeletedFinalStateUnknown{
		Obj: &configv1.Image{ObjectMeta: metav1.ObjectMeta{Name: "cluster"}},
	})
	if deleteController.crWorkqueue.Len() != 1 {
		t.Fatal("cluster image config tombstone did not queue a samples config reconcile")
	}
}
